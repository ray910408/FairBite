# 已結案待辦封存

從 `TODOS.md` 移出的已完成項目，保留原本的分組與編號（像 migration `0003` 的註解仍提到 `#5`），方便日後追查脈絡。現行未結案的項目請看根目錄的 `TODOS.md`。

## 搜尋、資料模型與引擎

- **舊房間超過 30 天重開時顯示過期快取** — 已結案：決定房間採一次性生命週期，定案後不提供重開（ADR-0004），因此不需要重刷或過期標示。
- **`dining_history.room_id` 刪除語意與個人歷史矛盾** — 已結案：migration `0011` 將 `room_id` 改為可空並設定 `on delete set null`，刪房時保留個人同席紀錄（ADR-0002）。
- **刪房後足跡頁與偏好學習讀不到餐廳名稱** — 已結案：migration `0022` 在 `restaurants_select` 的 RLS 補上「自己同席紀錄有參照的餐廳可讀」條件，刪房後不再降級顯示「餐廳已下架」。
- **`restaurants.cuisine_tags` 缺少 jsonb 元素型別檢查** — 已結案：migration `0021` 補上元素型別 CHECK。
- **均勻倍率標籤洗版（每個候選都長一樣的加減權 chip）** — 已結案：`web/src/lib/probability.ts` 的 `decisiveFactors` 會收起倍率正好為 1、以及所有可抽候選的因素、原始倍率與原因完全相同的 chip；後端 trace 與 `/search` 回應仍維持完整資料。
- **`dining_history` 缺足跡頁排序索引** — 已結案：migration `0022` 補上 `(user_id, decided_at desc)` 索引。
- **菜系選項與 Google 類型映射缺口** — 初次修正補了 `cantonese`、`hotpot`（migration `0018`）並移除 `sichuan`，但後來實測發現當初只檢查「app 選項 → 轉得出來」，漏看反向「Google 實際回的 type → 有沒有被映射」，例如 `taiwanese_restaurant` 原本被漏掉。後續已連同雙向對照表與 `0024` 一併補齊。
- **連鎖店去重把已歇業分店丟掉，沒留下 tombstone** — 已結案：讓 `dedupeChains` 一併回傳被捨棄的歇業分店 `place_id`，交由 handler 併入 `closedIDs` 寫入 tombstone。
- **`beef_noodle` 沒有對應標籤導致「不吃牛」失效** — 已結案（Stage B1）：Google place types 無法證明食材，依 ADR-0001 移除 `no_beef` 與 `no_pork` 的介面與推斷邏輯，後端相容期安全忽略舊值（Stage B2 清理留在 `TODOS.md`）。
- **`limiterStore` per-user map 未清理造成長時間運行記憶體緩慢成長** — 已結案：`limiterStore` 改為每分鐘回收閒置滿一分鐘且額度已滿的 bucket，並設 10,000 筆上限。
- **搜尋進行中房間被刪仍回 500** — 已結案：當唯一成員在外部 Places 呼叫期間從另一分頁退房刪房時，`checkSearchSnapshot`、`freezeSearchCandidates` 與 `rejectChangedSearchSnapshot` 皆改正確處理 `ErrRoomNotFound`，統一回 404「房間不存在」，並補上三條路徑的回歸測試。

## 安全性、權限與測試基建

- **Playwright 雙瀏覽器完整流程 E2E** — 已完成並接入 CI：`web/e2e/full-loop.spec.ts` 涵蓋建房、邀請加入、條件設定、搜尋、投票／否決、抽選、結果同步與導航連結，並由 `.github/workflows/ci.yml` 的 `e2e` job 在每次 PR 自動執行。先前嚴格條件房因時段跳過的問題也已移除，改為固定測試用餐時間（15:00／15:30）。
- **#1 `join_room` 直打 PostgREST 沒有限流** — 已結案：資料庫層透過 `join_attempts` 限制每位使用者每分鐘最多 10 次嘗試，後來 `resolve_room_invite` 也共用同一份額度。
- **#2 `react-router` RSC 安全漏洞（GHSA-qwww-vcr4-c8h2）** — 已結案：升級至 7.18.2，確認 `npm audit` 無告警。
- **#3 `rooms` UPDATE 權限過寬與預設 TRUNCATE 權限** — 已結案：`authenticated` 對 `rooms` 的 UPDATE 權限已收窄為欄級（`exploration`、`meal_time`、`cuisine_filter`、後來再加上 `accessibility_mode`），並撤銷 `anon`/`authenticated` 在 `public` schema 的所有 `TRUNCATE` 權限。
- **#5 `guard_room_columns` 缺少 `SET search_path`** — 已結案：函式已補上 `SET search_path TO 'public'`。
- **#13 `createRoom` 透傳後端原始錯誤訊息** — 已結案：比照 `joinRoom`，`create_room` 已知的錯誤原文換成畫面用詞，其餘（網路、PostgREST 英文、DB 內部檢查）一律顯示「發起聚餐失敗，請稍後再試」。
- **#16 搜尋按鈕沒擋連點** — 已結案：前端在 `RoomPage.tsx` 加上 `searchInFlight` ref，後端加上每房 single-flight 保護，E2E 也已驗證連點只會送出一次請求。
- **#17 首次載入暫時失敗誤顯示「找不到房間」** — 已結案：`useRoom.ts` 區分載入中、查無房間與暫時性錯誤三種狀態，只有真的查無房間才顯示該畫面。
- **其他測試小項** — 已結案：E2E 補回地圖渲染檢查、`mealTimeForE2E` 補上緩衝時間、移除 `mockdata.go` 中殘留的 `sichuan` 孤兒標籤。

## 線上站 QA 與前端細節修正

- **預設條件在台北 101 幾乎把所有店都濾光（ISSUE-002）** — 已結案：原本拿每個 Google 價位層級的最高台幣金額去比對預算，導致 NT$300 預算把大量平價店也擋掉；後來改成先把預算對映成可接受的最高 Google `price_level` 再比對，實測保留率已恢復正常。
- **足跡頁 3/5 星只畫 3 顆實心星看不出滿分（ISSUE-005）** — 已結案：清單列改為固定顯示 5 顆星，未達分數的以空心星表示。
- **PostgREST 閒置後首次查詢間歇回 401（ISSUE-006）** — 已結案：查明是 PostgREST v14.15 快取時鐘導致剛簽發的 JWT 被誤判為 `PGRST303 JWT issued at future`，在 `web/src/lib/supabase.ts` 的 fetch 包裝裡針對該錯誤隔 1 秒原樣重試一次。
- **邀請碼輸入欄未在前端驗證長度與格式（ISSUE-008）** — 已結案：表單加上 `minLength`/`maxLength = 12` 與十六進位 `pattern` 驗證。
- **封鎖網站資料時讀取忽略清單或升級標記會拋出未處理錯誤** — 已結案：忽略清單改集中到 `web/src/lib/dismissed.ts` 加上 `try/catch`；首頁讀取不到升級標記時當作沒有，讓一般會員仍可正常建房（半升級帳號仍由資料庫 `create_room` 把關）。
- **按「我準備好了」到條件寫完前仍可拖動滑桿** — 已結案：等待條件送出期間表單一併鎖定，失敗或地點變動時才解凍。
- **加入頁多房籍時「取消並回原房」固定跳回第一間** — 已結案：該按鈕改為只有單一房籍時顯示，多房籍時由各房獨立的「回到 XXX」按鈕返回。
- **大字級在窄螢幕下步驟列折行排版不均** — 已結案：`RoomHeader.tsx` 的步驟列在容器窄於 `17.75rem` 時改為固定 3+2 網格排版，並對齊房間標頭內距。
- **LocationPicker 錯誤處理補完** — 已結案：Leaflet 動態載入失敗時在地圖上方顯示說明（獨立於搜尋／定位錯誤，不會被它們清掉）；地點搜尋逾時、離線或回應讀取失敗改成中文提示；錯誤訊息的 `role="alert"` 先前已補上。
- **登入與註冊分頁切換會帶走密碼欄** — 已結案：切換模式時清空密碼欄（`AuthPage.tsx`）。
- **多房籍清單排序未固定** — 已結案：`fetchLeaveRooms` 回傳前依房間 id 排序，確認框的排列順序固定。
- **封鎖網站資料（storage）與加入頁的三個邊界問題** — 已結案：`AuthPage` 讀升級標記改成讀不到就當作沒有，升級寄信前先探測儲存、封鎖時直接說明而不打後端；`GuestRegistrationPrompt` 寫回跳路徑包上 `try/catch`；加入頁多房確認框文案改為「加入新的聚餐會一次全部退出」，送出中停用取消與回房按鈕。
