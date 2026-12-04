# ADR-0011：Realtime 停發 DELETE，改由 rooms 的 UPDATE 通知重抓

## 背景與決定

在本機實測 Supabase Realtime（v2.120.3）時確認，官方對 `postgres_changes` 的 DELETE 事件並不套用 RLS：`realtime.apply_rls` 遇到 DELETE 會直接放行給所有訂閱者（只把舊資料裁到主鍵）。這代表任何已登入的非成員（包括訪客）只要訂閱其他房間的 `room_id`，就能收到該房的投票刪除（誰收回或被清了哪張否決）、初選圈選刪除、退房與候選清空事件。

為了徹底堵住這個外洩面，我們決定：
1. 把 `supabase_realtime` publication 的 DELETE 推播關掉（`pubdelete = false`）；
2. 在每張有進 publication 且帶 `room_id` 的房內資料表上，掛一個 statement 層級的 `AFTER DELETE` trigger，讓它遞增 `rooms.delete_version`。

這樣一來，資料被刪除時，同房成員會經由受 RLS 把關的 `rooms` UPDATE 事件收到通知並重新抓資料，非成員則完全收不到任何消息。

## 曾考慮過的其他做法

- **停發 DELETE + 遞增 `rooms.delete_version`（採用）**：一個 migration 就能覆蓋現有和未來所有房內表，前端本來就只把 Realtime 事件當作「該重抓了」的訊號，幾乎零改動。
- **改用 Broadcast from Database 私人頻道 + `realtime.messages` RLS**：官方推薦且可自訂 payload，但前端訂閱方式和 8 張表的推播邏輯都要重寫，目前並不需要事件內容，成本太高，不採用。
- **全部改軟刪除（UPDATE 旗標）**：所有查詢、主鍵約束與重投邏輯都得跟著改，侵入性太大，不採用。
- **調整 `REPLICA IDENTITY`**：無效。`FULL` 還是只裁出主鍵，`NOTHING` 則會讓發布中的表直接不能 DELETE。

## 後續影響

- 以後新增房內資料表時，要嘛不加入 `supabase_realtime` publication，要嘛就掛上 `signal_room_delete` trigger；`supabase/tests/realtime_delete_privacy_test.sql` 會自動比對兩者，並檢查 `pubdelete = false`。
- 由 `rooms` 自己的 `BEFORE UPDATE` trigger 清理子表時不另外發訊號，因為外層那筆 `rooms` UPDATE 本身就會推播。外鍵 cascade 刪除會照常遞增；同一筆交易產生多個事件時，前端會依 `commit_timestamp` 去重，只重抓一次。
- 後端原本各流程就已經先對 `rooms` 列上 `FOR UPDATE` 鎖，在刪除時順手遞增同一列 `rooms` 不會增加新的鎖順序風險。
- 同一人開兩個分頁時，在 A 分頁退房，B 分頁不會立刻收到離席事件——以前會收到其實就是靠 DELETE 不驗 RLS 這個漏洞。現在 B 分頁已非成員、收不到 `rooms` UPDATE，會在下次操作或重連時才發現自己已離房。
- 這個防護依賴線上的 publication 設定，如果有人在 Supabase Dashboard（Database → Publications）手動把 Delete 打開，防護會無聲失效；部署檢查步驟已寫入 `docs/deploy.md`。
