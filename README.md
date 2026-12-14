# 今天吃什麼（FairBite）

這是一個多人聚餐決策的 Web App：大家進同一個房間各自填條件，後端把不合資格的餐廳濾掉，再算出每家店的中選機率跟理由，最後交給伺服器用加權隨機抽出來。

其他文件：
- 名詞定義：`CONTEXT.md`
- 設計取捨紀錄：`docs/adr/`
- 三分鐘雙瀏覽器展示腳本：`docs/demo-script.md`
- 未結案待辦與已知限制：`TODOS.md`
- 上線部署步驟：`docs/deploy.md`

## 使用流程

首頁除了發起聚餐，還附了一個獨立的「簡易轉盤」：展開後可以自己新增或刪除 2–20 個選項，等機率抽、可以一直重轉。這些選項只存在當下頁面，重新整理就清空，不需要建房，也不會記進用餐紀錄。

正式的多人決策流程如下：

1. **發起聚餐**：房主在首頁按「發起聚餐」建立房間，拿到 12 碼邀請碼、邀請連結與 QR code。
2. **加入房間**：其他人輸入邀請碼或掃 QR code 進房。首次掃碼的訪客只要填暱稱就能完整參與（填條件、初選、投票、改地點表決，甚至接任房主），等定案後再決定要不要註冊保留紀錄；只有建立新房或擔任房主發起搜尋時才需要正式帳號。成員加入時不需要交出定位，搜尋圓心一律由房主決定。
3. **設定條件與準備**：
   - 房主在準備階段設定用餐時間（預設「馬上出發」，也可指定今天或明天的某個時間）、選店方向（常去的店／都可以／多試新店）、無障礙模式、出發點（用餐地點）以及菜系過濾。
   - 每位成員各自設定預算上限（100–1600）、料理偏好（選單之外還能加 1 個 1–10 字的自訂菜系）、飲食禁忌（素食）、距離偏好、交通方式與 Google 評分偏好。
   - 非房主成員填完後按「我準備好了」鎖定自己的條件（可取消解凍）；房主不用按。
4. **搜尋與候選**：所有非房主都準備好、且房主選好出發點後，就可以開始搜尋，此時全員條件會同步凍結。畫面會列出每家候選的中選機率與加減權原因，被排除的店也會寫明理由；可抽的 Google 店家會附上「在 Google Maps 查看」連結。
   - 還沒進入投票前，房主可以按「修改條件」退回準備階段重設條件再搜一次（房間、成員、邀請碼與既有的曝光統計都會保留）。
   - 如果可抽的候選超過成員人數三倍，大家可以發起「初選表決」，嚴格過半就進入初選階段：每人各自圈選 3–5 家，全員圈滿後再開始投票，沒人圈的店就先淘汰。
5. **投票與改地點**：進入投票後，成員可以對候選按贊成（加權）或否決（移出轉盤；每人同時最多 2 個否決，投票期間隨時可以收回）。投票同時也開放「改地點表決」，只要全體成員（含房主）嚴格過半同意，就會暫停投票讓房主重選地點並重新搜尋。
6. **抽選與確認**：房主啟動轉盤後，伺服器會依當下機率做加權隨機，留存 seed 和機率快照，讓所有人同步停在同一家。抽中後先進入「待確認」狀態：房主可以按「確認就吃這家」正式定案，或按「排除這家並重轉」把這家移出本批候選再抽一次（如果全部都被排除，就退回準備階段重搜）。
7. **評分與足跡**：正式定案後，結果卡提供 Google Maps 導航連結，也可以順手打個餐後評分（隨時可跳過）。「足跡」頁會整理你個人的所有同席紀錄、補評分入口和統計資訊。
8. **離席**：從房間頁或足跡頁回首頁就視同退房，系統會先跳確認框（已經定案且只有這一間房時，按「完成，回到首頁」會直接退房）。房主退房由最早加入的人接手（註冊成員優先於訪客），最後一個人退房就會刪掉房間，但每個人的同席紀錄都不受影響。

## 系統架構

```mermaid
flowchart TB
  subgraph W["前端 — web/（React + Vite）"]
    UI["HomePage / JoinPage / RoomPage / HistoryPage<br/>ConditionsForm / RoomSettings / Wheel"]
  end

  subgraph G["Go API — server/（:8787）"]
    MW["CORS → JWKS 驗證 → per-user 限流"]
    H["handlers<br/>search / edit-conditions / shortlist / start-voting<br/>vote / location-vote / location / draw / confirm / redraw / leave"]
    AUTH["auth hooks<br/>before-user-created / validate-upgrade-email"]
    E["engine<br/>硬性過濾 + 權重因素 → 機率"]
    D["draw<br/>保留 seed 的加權隨機"]
    P["PlacesProvider"]
  end

  subgraph S["Supabase Postgres（RLS）"]
    T["rooms / room_members / room_candidates / votes / draws<br/>location_change_votes / shortlist_votes / shortlist_picks"]
    HI["dining_history — 個人同席紀錄（跨房間）"]
    C["restaurants — 30 天快取"]
  end

  GP["Google Places API (New)"]

  UI -->|"PostgREST：create_room / join_room / set_member_ready RPC、寫條件、讀候選"| T
  T -->|"Realtime postgres_changes（依房間頻道推播）"| UI
  UI -->|"POST /api/rooms/:id/…、/api/leave、/api/auth/…"| MW
  MW --> H
  MW --> AUTH
  H --> E --> D
  H --> P
  P -->|"有設定 GOOGLE_PLACES_API_KEY"| GP
  P -->|"未設定：台北車站周邊 14 家 mock"| C
  GP -->|"失敗時降級改用快取 + 畫面提示"| C
  C --> H
  H -->|"pgxpool（service role）"| T
  UI -->|"PostgREST：足跡頁讀自己紀錄、寫餐後評分"| HI
  H -->|"正式定案寫入；計分時讀取（近期／曝光／滿足度）"| HI
```

整套系統的分工很單純：**讀取資料和更新個人條件直接打 Supabase，會牽動全房狀態的動作一律走 Go API。**

直接打 Supabase 的操作（建房、加入、改個人條件、改房主設定、讀候選與票數）由 RLS 逐列保護，資料異動後透過 Realtime 通知同房其他人重抓（Realtime 不直接訂閱 `room_candidates`，也不推播 DELETE，改由 `rooms` 表的版本更新帶動同步）。至於搜尋、修改條件、初選、投票、改地點、抽選、確認定案與退房，都需要在同一筆資料庫交易裡鎖住房間並保持多張表一致，所以集中交給 Go API 用 service role 處理。

搜尋回來的餐廳會存進 `restaurants` 快取（配合 Google 條款，最多保存 30 天）。如果 Google Places 呼叫失敗，後端會改用快取資料並在回應標記 `degraded`，前端同步顯示降級提示；已歇業的店家會記下 tombstone，之後不再出現在候選名單。Google 來源的餐廳會自動顯示「餐廳資料 Powered by Google」歸因。天氣判斷使用免金鑰的 Open-Meteo（CC BY 4.0）。

### 房間同步與操作版本

Web 用 `room_snapshot` 一次讀取房間快照。Realtime 負責通知重抓，`useRoomSnapshot` 負責驗證資料和套用快照。投票與圈選的成功回應只能更新送出時的那份快照。收到 HTTP 409 時，Web 保留錯誤訊息並重抓，避免自動重送操作。

搜尋、開始投票、修改條件、取消初選、抽選與投票的 JSON 欄位 `version` 都帶畫面上的 `search_version`。確認與重轉使用抽選的 `draw_version`。新版 Web 投票加上 `compact: true`，成功時回 HTTP 204。Go 保留舊版無版本命令及完整投票回應的相容性。部署順序為 DB、Go、Web，已開啟的舊頁面要重新載入才會送出版本。若另有客戶端直接訂閱候選列，先查看[Realtime 部署注意事項](docs/deploy.md)。

初選門檻及否決額度由 Go 定義。調整規則後在 `server/` 執行 `go generate .` 更新 `web/src/lib/roomRules.ts`，`go test ./...` 會檢查兩端是否一致。詳見[房間同步與投票壓測](docs/room-consistency-2026-12-14.md)。

## 本地啟動

第一次啟動前，先把 `server/.env.example` 複製成 `server/.env` 並填入本機設定（`.gitignore` 已排除它）。Go server 啟動時會用 `godotenv` 讀取，實際環境變數的優先順序高於 `.env`，上線時直接由部署平台注入即可。

Windows 可以直接用腳本一鍵啟動（會自動起 Supabase，並另開視窗跑 Go API 與 Vite）：

```powershell
.\dev.ps1          # 桌機開發，啟動後自動開瀏覽器
.\dev.ps1 -Lan     # 手機同網段測試，會印出區網網址
```

Vite 開發伺服器固定開 HTTPS，並用同源 `/api` 和 `/supabase` proxy 轉送 Go API、Supabase HTTP 與 Realtime WebSocket，避免 mixed content。第一次開啟自簽憑證頁面時，在瀏覽器點「進階」→「繼續前往」即可（手機連區網網址也要按一次）。`web/.env.local` 填本機 anon key，並把 `VITE_API_URL` 留空、`VITE_SUPABASE_URL` 設為 `/supabase`。

`supabase/config.toml` 預設只允許 `https://localhost:5173` 與 `https://127.0.0.1:5173` 作為 Auth redirect；如果本機已經有跑中的 Supabase，改完設定要重啟才會生效。用區網網址、隔離 stack 或其他 port 測試時，記得把對應網址加進 allowlist 再重啟。

想手動啟動（或在 macOS / Linux），開三個終端機分別跑：

```bash
# 1. Supabase local stack
supabase start        # 記下輸出的 anon key

# 2. Go API
cd server && cp .env.example .env   # 首次才需要複製
go run .

# 3. 前端
cd web && npm i && npm run dev      # web/.env.local 填 anon key 與上述同源路徑
```

新版 Supabase CLI 本機簽發的是 ES256 token，請統一用 JWKS 驗證；`SUPABASE_JWT_SECRET` 只留給還在用舊版對稱簽章（HS256）的專案。

### Go 環境變數

| 變數名稱 | 必填 | 說明 |
| --- | --- | --- |
| `SUPABASE_DB_URL` | 是 | Postgres 連線字串，用來寫入候選、投票與抽選資料。 |
| `SUPABASE_JWKS_URL` | 是 | 驗證前端 access token 用的 JWKS 端點（ES256）。 |
| `GOOGLE_PLACES_API_KEY` | 否 | 沒設就改用台北車站周邊的 14 家 mock 餐廳。只在 Go server 使用，絕不放進前端。 |
| `SIGNUP_HOOK_SECRET` | 否 | Supabase Before User Created HTTP hook 的簽章密鑰（正式啟用註冊 Email MX 檢查時必填）。 |
| `APP_TZ` | 否 | 預設 `Asia/Taipei`，當作備用時區；餐廳營業判斷會優先採用餐廳本身所在的時區。 |
| `PORT` | 否 | 預設 `8787`。 |
| `WEB_ORIGIN` | 否 | 前後端分開部署、跨來源呼叫 Go API 時允許的 CORS 來源，預設 `http://localhost:5173`。本機走 Vite proxy 時不需特別調整。 |

## 測試

從 repo 根目錄執行。

Git Bash：

```bash
supabase test db                                   # RLS 與資料庫 pgTAP 測試
(cd server && go test ./...)                       # 引擎、抽選、auth 單元測試
(cd server && TEST_DATABASE_URL='postgresql://postgres:postgres@127.0.0.1:54322/postgres' go test ./... -run 'TestSearchAndDraw|TestSearchEdge' -v)
(cd web && npm test)                               # 前端單元與元件測試
(cd web && npm run lint)                           # ESLint（含 rules-of-hooks）
(cd web && npm run build)                          # TypeScript 檢查與打包
```

PowerShell：

```powershell
supabase test db
Push-Location server; go test ./...; Pop-Location
Push-Location server; $env:TEST_DATABASE_URL = 'postgresql://postgres:postgres@127.0.0.1:54322/postgres'; go test ./... -run 'TestSearchAndDraw|TestSearchEdge' -v; Pop-Location
Push-Location web; npm test; Pop-Location
Push-Location web; npm run lint; Pop-Location
Push-Location web; npm run build; Pop-Location
```

## E2E 測試

跑多瀏覽器完整流程 E2E 之前，先把 Supabase local、Go API（不設 `GOOGLE_PLACES_API_KEY`，使用 mock provider）與 Vite dev server 都起起來。`supabase/config.toml` 已預設開啟匿名登入、manual linking、Email confirmation 與本地 redirect，測試會從本機 Mailpit 收驗證信，請不要對正式環境執行。

另開一個 PowerShell 視窗執行：

```powershell
$env:PLAYWRIGHT_BROWSERS_PATH = "0"
$env:TEST_MAILPIT_URL = "http://127.0.0.1:54324"
cd web
npx playwright install chromium   # 首次執行需要下載瀏覽器
npm run e2e
```

如果是跑在隔離 stack 或不同 port，請同步調整 Auth redirect、`TEST_MAILPIT_URL` 和 `PLAYWRIGHT_BASE_URL`（預設 `https://localhost:5173`）。

GitHub Actions 的 `e2e` job（`.github/workflows/ci.yml`）在每個 PR 與 push 到 `main` 時會跑同一套測試：自動啟動全新的 `supabase start`、mock 模式的 Go API 與 Vite dev server，anon key 在執行時直接從 `supabase status -o env` 讀取。測試前會先暖機等一次 Realtime 訂閱成功，並固定用 `TZ=Asia/Taipei` 讓模擬餐廳的營業時間對齊。測試失敗時會把 Playwright report、trace 和服務 log 上傳為 `e2e-report` artifact。
