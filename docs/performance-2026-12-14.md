# FairBite 後端與資料庫效能驗證

2026-12-14，基準為 `01c718e`，新版為 `codex/fairbite-performance` 的工作樹。使用隔離的本機 Supabase、PostgreSQL 17.6、Go 1.26.10。資料全部來自測試 fixture。以下耗時單位為 ms，尾端延遲以 p95 表示。計時不含測資建立和清理。

## 投票

每房 60 家可投餐廳。每位使用者交替投贊成票與收回，先暖身 2 次，再連續 20 次。各情境重複 3 輪，每欄取三輪的中位數。每版計時 2,220 次，合計 4,440 次，HTTP 非 200 為 0。從 Go 的 httptest 進入完整 handler 和 JWT 驗證，連接實際 PostgreSQL，連線池上限 24。沒有外部網路延遲、瀏覽器渲染或 Places 計費。這是連續送票的高負載測試，沒有模擬人類操作間隔。

| 房間 × 每房人數 | 原 p50 | 新 p50 | 原 p95 | 新 p95 | p95 降幅 | 原票／秒 | 新票／秒 |
|---|---:|---:|---:|---:|---:|---:|---:|
| 1 × 1 | 12.445 | 8.360 | 14.261 | 9.536 | 33.1% | 79.95 | 118.26 |
| 1 × 8 | 80.926 | 54.465 | 236.958 | 140.338 | 40.8% | 77.12 | 118.16 |
| 1 × 20 | 185.400 | 136.712 | 772.751 | 513.864 | 33.5% | 63.75 | 92.43 |
| 8 × 1 | 20.029 | 12.189 | 29.197 | 19.604 | 32.9% | 368.87 | 590.24 |

- 同房仍以房間鎖序列化。預查房籍和搜尋版本、BEGIN、條件 UPDATE RETURNING、鎖內資格與額度查詢、投票寫入、兩批重算讀取、差異寫入、COMMIT，共 9 次程式層 DB 操作。原本贊成票 18 次，否決票 19 次。實際協定往返受 pgx 預備語句和批次影響。
- 新搜尋仍替換全部候選，重算只更新分數或排除資訊有變的列。變更透過 rooms.delete_version 通知，沒有逐家訂閱。保留搜尋時曝光、菜系命中、重抽與初選排除旗標。
- 20 人場景每票 WAL 估計從 55,515 降到 54,505 bytes，約 1.8%。機率正規化常使大部分候選一起變動。LSN 差包含叢集其他活動。此測試沒有獨立量鎖等待或鎖持有時間。
- 基準在兩份新 migration 前測量。新版投票數據包含新索引，測完後另調整 authenticated SELECT 政策。Go 投票使用伺服器連線，不走該政策。調整後再跑整合、競態、權限和 E2E。

## 房間同步

同一個已有新索引及最終 RLS 政策的資料庫，同一訪客工作階段，20 位成員、60 家店、19 票。透過本機 HTTP 到 PostgREST。兩種讀法交替，每種先暖身 3 次再測 50 次，重複 3 輪。多人數字是所有並行讀取完成的整批時間，沒有量 Realtime 事件抵達或 UI 重繪。

| 同時刷新數 | 原本 8 個平行請求 p50 / p95 | 單一快照 p50 / p95 | 每批請求數 |
|---|---:|---:|---:|
| 1 | 9.580 / 11.247 | 11.464 / 12.908 | 8 → 1 |
| 8 | 45.920 / 60.067 | 17.648 / 19.888 | 64 → 8 |

單讀者 p95 多 1.661 ms，8 個讀者同刷 p95 降低 66.9%。選用快照可讓同一次刷新讀到同一交易快照，並降低瞬間連線需求。大廳不查六組明細。背景事件合併到最多一輪在途和一輪待補抓，手動動作仍可立即更新。未把單讀者測試當成多人端到端的體感改善。

第一版 RPC 在舊政策下 p95 約 26.7 ms，原平行讀取約 19.4 ms。檢查執行計畫後，候選、票和餐廳改用呼叫者房籍集合做 SELECT 授權。room_members 沿用既有 RLS，RPC 以 SECURITY INVOKER 執行。保留非成員隔離、退房後撤權、個人足跡可讀和隱藏出發座標的測試。

## 大樣本資料讀取

同一個 Go 測試檔在兩版各執行 1 次暖身、9 次計時。暫存表和合成資料隨交易回滾。包含 pgx 收取、Go 解碼、距離計算或 EMA，沒有計入 Google Places 呼叫失敗前的等待。

| 工作負載 | 原中位數 | 新中位數 | 加速 |
|---|---:|---:|---:|
| 10 萬家 Google 快取，1 公里範圍 | 218.918 | 1.034 | 211.72× |
| 32 人各 5,000 筆歷史，查 8 人各最近 20 筆有效樣本 | 16.084 | 1.030 | 15.62× |

兩版的 56 家餐廳 ID 及排列順序、各成員 EMA 的 SHA-256 都相同。快取走球面外接矩形與部分索引，再精算 Haversine。測試覆蓋日界線、南北極與矩形角落。EMA 以 LATERAL 限制各人樣本，保留同時戳以 ID 排序、rating 優先與無效樣本跳過。大型樣本的倍率不能外推為每次搜尋、每次投票或整體系統的倍率。

## 功能與品質結果

- Windows Go 測試記錄有 224 個通過的頂層測試，含子測試共 629 項通過。訪客升級、實際 DNS 與負載測試另行啟用。Linux Go 1.26.10 容器執行含 DB、投票及大樣本讀取的 `-race`，4 個套件全通過。
- pgTAP 通過 13 檔、249 項，含跨房、直接讀取、離房撤權與歷史授權。Vitest 通過 47 檔、646 項，Playwright 通過 12 項。Vite 測試紀錄有 WebSocket 連線重設與對端關閉訊息，未造成雙使用者同步斷言失敗。
- 前端 lint、build、Go vet、Git 差異檢查通過。Windows 上直接跑 golangci-lint 會因未修改的 CRLF 檔案回報 gofmt，依 Git 的 LF 格式製作測試副本再跑 v2.15.0 得到 0 issues。

## 驗證與重跑

1. 在獨立 Supabase 測試專案套用對應版本 migrations。先跑原版，再套用 `20261214000100_room_performance.sql` 和 `20261214000200_room_read_policies.sql`。正式發布順序為 DB、Go、Web。新 Web 依賴 room_snapshot，回退時先回退 Web。大型資料表請先在 staging 評估一般 CREATE INDEX 的寫入阻塞。
2. 進入 server，將 TEST_DATABASE_URL 指向獨立測試庫。兩個負載版本使用相同 pool_max_conns=24。原版另複製本分支的 vote_load_test.go、read_load_test.go 到同一個 Go 套件。測試會寫入資料，勿指向共用環境。
3. 在 PowerShell 設定以下負載選項。房間 HTTP 測試另需隔離站的 TEST_SUPABASE_URL 與 TEST_SUPABASE_ANON_KEY，並開啟匿名登入。

```powershell
$env:FAIRBITE_LOAD_TEST = '1'
go test -count=3 -timeout=5m -run '^TestVoteLoad$' -v .
# 基準用 0，新版用 1，控制暫存餐廳表的部分索引
$env:FAIRBITE_COORD_INDEX = '1'
go test -count=1 -timeout=3m -run '^TestReadLoad$' -v .
# 新版 DB 上交替比較舊版八路讀取與新版 RPC
go test -count=3 -timeout=5m -run '^TestSnapshotLoad$' -v .
$env:FAIRBITE_LOAD_TEST = '0'
```

4. 跑 `go test -race ./...`、`go vet ./...`、`golangci-lint run ./...`、`supabase test db`，以及 web 的 `npm run lint`、`npm test`、`npm run build` 與 `npm run e2e`。E2E 使用本地 Auth、Mailpit、Realtime 和 mock Places。
5. 本次原始輸出在工作樹的 `.cache/fbperf/`，含 baseline.log、final.log、read-before.log、read-after.log、burst.log、pgtap.log、race-final.log、vitest.log、live-final.log、e2e-final.log。這些檔案由 Git 忽略，請用上列測試在其他工作樹重建。
