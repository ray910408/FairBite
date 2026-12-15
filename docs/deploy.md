# 部署上線指南

這套服務分三個地方託管：前端在 GitHub Pages（靜態網頁）、後端在 Render（Go API）、資料庫與認證在 Supabase Cloud。

第一次架設請按下面 1 → 4 的順序做，因為 Supabase 建立好之後拿到的連線資訊和金鑰，是後面兩步要填的設定值。

## 1. Supabase Cloud

1. 到 <https://supabase.com/dashboard> 建立新專案。目前正式環境的 project ref 是 `zltocdydngmdnutzarlq`，區域選 Southeast Asia / Singapore（`ap-southeast-1`），跟 Render 在同一個區域以減少延遲。
2. 在本機把 migrations 推上雲端（執行 `link` 時會提示輸入資料庫密碼）：

   ```bash
   supabase link --project-ref zltocdydngmdnutzarlq
   supabase db push
   ```

3. 到 Dashboard 調整 Authentication 設定，確保跟訪客升級流程一致：
   - **Sign In / Providers**：打開 **Anonymous Sign-Ins** 和 Email provider。
   - **Email**：打開 **Confirm email**。新註冊帳號和訪客升級綁定 Email 都要收信驗證，驗證前不能建立新房。
   - **Security**：打開 **Allow manual linking**，讓匿名訪客升級成正式帳號時保留原 UID，不要多建第二個帳號。
   - **Passwords**：**Minimum password length 設為 8**（跟本機 `supabase/config.toml` 和前端表單一致）。**Secure password change 維持關閉**，因為訪客升級是在原本的匿名 session 上呼叫 `updateUser({ password })`，開了會要求重新登入而卡住流程。
   - **Attack Protection**：不要單獨在 Dashboard 打開 CAPTCHA。目前前端的 `signInAnonymously` 和 `signUp` 還沒接 `captchaToken`，直接開會讓所有登入和註冊都失敗，要開必須先補前端 Turnstile 整合。
   - **URL Configuration**：Site URL 填正式站網址，Redirect URLs 加上正式站的 auth hash route 和實際用到的 preview URL，不要把本機的 `127.0.0.1` 帶上去。

   > 注意：不要用 `supabase config push` 來套用這些設定。本機 `config.toml` 裡的 `site_url = "https://localhost:5173/#/auth"` 會一起被推上去，把正式站的登入導向弄壞。

4. 抄下三個值，下一步要用：
   - **Project URL**：`https://zltocdydngmdnutzarlq.supabase.co`
   - **anon public key**（Project Settings → API Keys）
   - **Session pooler 連線字串**（頂部 Connect → Session pooler 分頁，port `5432`）

   這裡要選 Session pooler 而不是 Transaction pooler：Go 後端用 `pgxpool.New` 預設的查詢模式，會走 prepared statement，但 Supavisor 的 transaction 模式（port `6543`）不支援（除非連線字串改加 `default_query_exec_mode=exec`）。直連網址（`db.<ref>.supabase.co`）則是 IPv6-only，Render free plan 連不上。

## 2. Render（Go API）

1. 到 Render Dashboard → New → **Blueprint**，選擇這個 repo，Render 會自動讀根目錄的 `render.yaml`。
2. 套用 Blueprint 時填入四個 `sync: false` 的環境變數：
   - `SUPABASE_DB_URL`：上一步抄的 Session pooler 連線字串（記得把 `[YOUR-PASSWORD]` 換成真正的密碼）
   - `SUPABASE_JWKS_URL`：`https://<ref>.supabase.co/auth/v1/.well-known/jwks.json`
   - `GOOGLE_PLACES_API_KEY`：GCP 的 Places API (New) 金鑰；不填的話會用 14 家 mock 餐廳
   - `SIGNUP_HOOK_SECRET`：先留空，照下方「註冊 Email 檢查」建好 hook 後再填進去重部署
3. 部署完打一次健康檢查確認上線：

   ```bash
   curl https://fairbite.onrender.com/healthz
   ```

   回應裡的 `commit` 來自 Render 自動注入的 `RENDER_GIT_COMMIT`，CI 部署流程會靠它確認新版本已經上線。
4. 到 Render Settings → **Auto-Deploy** 改成 **Off**，再到 **Deploy Hook** 複製 URL，存成 GitHub repo secret `RENDER_DEPLOY_HOOK_URL`。日常發布統一交給 GitHub Actions 在跑完 DB migration 之後再觸發 Render，如果沒關 Auto-Deploy，Render 會在 schema 還沒更新前就先上新程式。

如果之後換了服務名稱，`WEB_ORIGIN` 不用動，但前端的 `VITE_API_URL` 要一起改。

`GO_VERSION` 必須跟 `server/go.mod` 裡的 Go 版本一致（`render.yaml` 只是備份，實際生效的是 Dashboard → Environment 裡的值）。要升 `go.mod` 版本前，先去 Dashboard 改 `GO_VERSION`，再合 PR。

### 關於 Render Free Plan 冷啟動

Render 免費方案閒置 15 分鐘後會休眠，下一個請求大約要等 50 秒才醒。為了減少使用者體感等待，登入／註冊頁和首頁載入時都會先送一支匿名的 `GET ${VITE_API_URL}/healthz` 預熱後端，趁使用者填資料或開房的時候讓服務先醒過來（本機開發未設 `VITE_API_URL` 時，Vite proxy 會把 `/healthz` 轉給 `127.0.0.1:8787`）。

這個預熱不做定時保活、不重試，也不會擋住表單操作。它只能降低冷啟動機率，如果使用者一進頁就馬上送出註冊，或停在頁面上太久才按，依然有可能遇到 Auth hook 逾時。

## 註冊 Email 檢查（Regex + DNS MX Hook）

新註冊和訪客升級綁定 Email 都會經過兩道檢查：前端和後端先做格式檢查（去頭尾空白、擋不完整網域、擋 local part 首尾或連續句點、TLD 限 2–63 個英文字母），Go hook 再查網域的 DNS MX 紀錄。沒有 MX、收到 Null MX（明確宣告不收信）或 DNS 查詢失敗一律拒絕，不回退去查 A/AAAA。要注意，通過 MX 只代表網域有收信設定，不代表這個信箱真的存在。

**只部署程式碼不會自動啟用這層保護**，必須在 Supabase 設定 Before User Created HTTP hook，才能連直接打 Auth API 的註冊一起擋住。既有帳號登入不受影響；匿名訪客建立時沒有 Email，hook 在驗完簽章確認是匿名建立後會放行，之後升級填 Email 時還是會走同一套檢查。缺少 Email 的非匿名請求一樣拒絕。

啟用步驟：

1. 先部署 Go 後端，確認公開 HTTPS 的 `POST /api/auth/before-user-created` 連得到。還沒設 secret 時應該回 `503`，設好後未簽章的請求回 `401`。
2. 到 Supabase Dashboard → Authentication → Hooks 建立 **Before User Created / HTTP**，URL 填 `https://<Go 後端網域>/api/auth/before-user-created` 並產生 signing secret。把完整的 `v1,whsec_<base64-secret>` 存進 Render 的 `SIGNUP_HOOK_SECRET`，重新部署後端（這個 secret 不要寫進 Git 或任何 `VITE_*` 變數）。
3. 確認後端已經上線且讀得到 secret，再把 hook 打開，同時保持 Confirm email 開啟。Supabase Auth hook 有約 5 秒的逾時上限（Go 端 DNS 查詢設 2 秒上限、不重試）。如果正式站還在用會休眠的 Render free plan，冷啟動很容易超過 5 秒導致註冊失敗；真正對外開放前，建議改用不休眠的方案，或把這支 hook 拆到不會冷啟動的服務上。不要靠放行 DNS 錯誤來繞過這個問題。
4. 用測試帳號直接跑註冊驗證：`23@d.d` 應該因格式被擋、`user@example.com` 應該因 Null MX 被擋、自己能收信的地址要能成功建帳，前兩筆不能出現在 `auth.users`。注意 hook 的業務拒絕是回 HTTP `200` 加上 `error.http_code = 422` 和 `error.message`，所以不能只看 HTTP status 判斷有沒有擋成功。
5. 如果啟用後異常，先看 Auth hook log 再處理；要回滾的話在 Dashboard 停用 hook 即可回到只檢查格式的舊行為（停用後 MX 保護會失效），不需要動資料庫或既有帳號。

本機想連同 hook 一起測的話，把同一個 `SIGNUP_HOOK_SECRET` 設給 Go server 與啟動 Supabase CLI 的環境，再在 `supabase/config.toml` 的 `[auth.hook.before_user_created]` 把 URI 指向 `http://host.docker.internal:8787/api/auth/before-user-created`（只改 `server/.env` 不會傳給 Supabase CLI）。

後端相關測試（在 `server/` 目錄下用 PowerShell 跑）：

```powershell
go test ./... -run '^TestSignup' -count=1
$env:TEST_SIGNUP_DNS = '1'
go test ./... -run '^TestSignupEmailLiveDNS$' -count=1 -v
Remove-Item Env:TEST_SIGNUP_DNS
```

第一支跑離線的格式、MX、簽章與路由測試；第二支會真的查外部 DNS，但不會建帳號。本機預設的 Auth stack 沒掛上游 HTTP hook，所以正式環境啟用時仍需實際測一次。

官方參考：[Before User Created Hook](https://supabase.com/docs/guides/auth/auth-hooks/before-user-created-hook)、[HTTP Hooks 錯誤處理](https://supabase.com/docs/guides/auth/auth-hooks#http-hooks)、[Null MX (RFC 7505)](https://www.rfc-editor.org/rfc/rfc7505.html)。

## 3. 前端環境設定

編輯 [`web/.env.production`](../web/.env.production)，把三個值換成正式環境的設定：

```dotenv
VITE_SUPABASE_URL=https://<ref>.supabase.co
VITE_SUPABASE_ANON_KEY=<anon key>
VITE_API_URL=https://fairbite.onrender.com
```

這三個值本來就會打包進前端 JS，屬於公開資訊；anon key 的資料權限交由 RLS 把關。資料庫連線字串、Places API key 與 hook secret 只放在 Render，絕不進前端。

## 4. GitHub Pages

1. 到 repo → Settings → Pages → Source 選 **GitHub Actions**（不要選 Deploy from a branch）。
2. push 到 `main` 後，`.github/workflows/deploy-pages.yml` 會自動建置並部署。
3. 開啟 <https://ray910408.github.io/FairBite/> 確認畫面正常。

前端使用 HashRouter（網址格式 `…/FairBite/#/room/<id>`）。因為 GitHub Pages 沒有伺服器端 SPA rewrite，`web/public/404.html` 會把一般路徑形式的深連結自動轉成 hash 路由。

## 日常發布流程（DB → API → Web）

每次 push 到 `main`，`deploy-pages.yml` 會照固定順序執行三個 job：

1. **`migrate`**：在 runner 上重跑所有 migrations、pgTAP 測試和需要 DB 的 Go 測試，全部通過才執行 `supabase db push`。
2. **`deploy-api`**：呼叫 Render Deploy Hook 指定部署這次的 commit（`ref=<sha>`），接著輪詢 `/healthz` 直到回傳的 `commit` 跟這次 SHA 一致。
3. **`deploy`**：build 前端並發布到 GitHub Pages。

這個流程需要在 GitHub repo 設定三個 secrets：`SUPABASE_ACCESS_TOKEN`（Supabase Account → Access Tokens）、`SUPABASE_DB_PASSWORD` 和 `RENDER_DEPLOY_HOOK_URL`，而且 Render 的 Auto-Deploy 要維持關閉。任一步失敗後面的 job 就不會跑，修完可以在 GitHub Actions 按 Re-run failed jobs。

這個順序是為了避免「新程式先上線，但資料庫欄位還沒加上去」的事故（早期沒先推 migration 導致線上建房、搜尋或重算壞掉過幾次）。但如果是相反情況——例如新 migration 會清資料、或要求舊版 Go 不能再寫入舊值（像 `0023`、`0024` 那種清理腳本）——就得拆成兩個 PR：先合程式碼並等 `deploy-api` 綠燈，再合 migration PR。

如果 GitHub Actions 故障需要手動推 migration，可以在本機執行：

```bash
supabase link --project-ref zltocdydngmdnutzarlq
supabase db push
```

## 重要歷史上線注意事項

以下是幾次重大架構或安全調整時留下的維運要點，後續排查或重建環境時需要留意：

### 投票、房間設定與初選快速通知（`20261215000100`、`20261215000200`）

依序部署 DB、Go、Web。先確認 Supabase 的 `realtime.send(jsonb,text,text,boolean)` 可供 API 和資料庫觸發器使用，並檢查 `realtime.messages` 沒有放寬讀寫的其他政策。先套用 `20261215000100_vote_refresh.sql`，再套用 `20261215000200_room_controls_refresh.sql`，用 `supabase test db` 在獨立測試庫驗證接收者權限與通知範圍。若目標環境缺少該函式，請先保留舊 API 和資料庫版本。

每筆投票交易對當下每位成員各送一個私人 `refresh` 訊號。準備階段的無障礙模式、選店方向、菜系過濾與用餐時間變更，以及初選表決和圈選的新增與撤回，透過資料庫觸發器沿用同一頻道。主題為 `vote:<user_id>:<room_id>`，內容不含設定值、票數與投票者，瀏覽器仍以 `room_snapshot` 為準。額外的訊號和原訂閱可能各觸發一次讀取，請留意 Realtime 訊息用量與 RPC 負載。若私人頻道無法訂閱，七張表的 `postgres_changes` 仍會通知，延遲可能增加。

用兩個帳號測試模式切換、初選表決、圈選、投票和收回，量測方式見[投票延遲驗證](vote-latency-2026-12-15.md)。回退時先回退 Web、Go，再移除 `20261215000200` 新增的五個觸發器與 `signal_room_controls()`，最後移除 `vote_refresh_receive` 政策。

### 候選改由房間通知（`20261214000300`）

部署前先確認其他客戶端是否直接訂閱 `room_candidates`。此 migration 會從 `supabase_realtime` 移除該表，保留資料與讀取方式。FairBite Web 訂閱 `rooms` 等七張表，收到通知後讀 `room_snapshot`。調整候選寫入流程時，若沒有階段或票數變更，仍須在同一交易內更新 `rooms.delete_version` 通知成員。

部署後檢查下列查詢。應包含 `rooms`、`room_members`、`draws`、`votes`、`location_change_votes`、`shortlist_votes`、`shortlist_picks`，且不含 `room_candidates`。若外部客戶端仍依賴逐列事件，可用 `alter publication supabase_realtime add table public.room_candidates` 恢復後續事件，已錯過的資料要另讀快照。

```sql
select tablename from pg_publication_tables
where pubname = 'supabase_realtime' and schemaname = 'public'
order by tablename;
```

### Realtime 停發 DELETE（ADR-0011，`20261004000100`）

上線或調整過 Supabase Publications 設定後，請到 SQL Editor 確認：

```sql
select pubdelete from pg_publication where pubname = 'supabase_realtime';
```

結果必須是 `false`。如果變成 `true`，代表有人在 Dashboard 重新打開了 Delete 推播，其他房間的刪除事件就會漏給非成員。

### 配額與歷史計分保護（`20260905000100`–`20260905000300`）

- 系統配額放在 `public.resource_quota_limits`（僅 DB 管理員可調）：建房 5 次／10 分鐘、20 次／UTC 日、最多 5 個活躍房（超過 24 小時的 lobby 不計入）；搜尋 5 次／10 分鐘、30 次／UTC 日；Google 最壞預留每帳號 120 次／日、全站 10,000 次／日；跨實例最多同時 4 個搜尋（45 秒 deadline／60 秒 lease）。額度計算採固定 10 分鐘視窗，失敗或沒用完的預留不會退款，刪房也不會重設額度。
- `20260905000300` 會把舊版候選與抽選快照封存到 `private_scoring` schema（僅 DB owner 可讀），避免早期資料暴露成員歷史；已抽選的舊房在畫面上會顯示「歷史機率已隱藏」。現行所有房間（不限人數）都會套用近期去過、曝光與滿足度計分，但不直接顯示精確歷史人次或公平校正對象（小房間仍可能從機率變化推敲出端倪，系統不承諾 differential privacy）。
- 當年正式站還有一筆舊的 `["no_pork"]` 飲食資料卡住 `20260905000100` 的欄位驗證，已透過 `supabase/repairs/20260906_legacy_dietary.sql` 備份至 `private_member_repairs.dietary_20260906` 並清成 `[]` 完成修復。

### 訪客升級、待確認抽選與改地點（`20260917`–`20260921` 系列）

這批改動把抽選拆成「抽中待確認 → 正式定案」（`draws` 改為每房每版本唯一）、加上改地點表決與訪客匿名身分，同時把準備狀態改成帶輪次版本的 `set_member_ready(room_id, ready, search_version)` RPC、讓 `resolve_room_invite` 和 `join_room` 共用每分鐘 10 次邀請額度。

如果要在全新環境部署或驗證這套流程，除了照順序跑完所有 migrations，記得在 Supabase Dashboard 確認已經開啟 Anonymous Sign-Ins、Allow manual linking、Confirm email、正確的 Redirect URLs 與 Before User Created hook。另外 Supabase Auth v2.194.0 驗證升級信時會先改 `is_anonymous = false` 再寫入已驗證的 email，資料庫 trigger 靠 pending confirmation 票據把關，驗收時別只看 `is_anonymous`。

### 2026-10 安全強化手動項目（`20261022000100`）

這個版本的程式與 migration 都向下相容，另外要在外部平台確認三件事：

1. Render Dashboard 的 `GO_VERSION` 更新到 `1.26.10`（Go 1.25 已停止安全更新）。
2. Supabase Dashboard 的密碼最短長度設為 8（只影響新密碼，不影響既有帳號）。
3. GCP Console 對 Places API (New) 設定每日請求上限和帳務預算警報——資料庫裡的 `global_paid_daily_limit` 只管得到自家後端，擋不住金鑰外流後在別處被盜用。

這版也帶入幾項行為調整：房主退房時註冊成員優先繼任（若全員皆訪客，接手的訪客按搜尋會回 403 要求先註冊）；單房人數上限 20 人；`profiles.default_prefs` 上限 4KB 且必須是 JSON object；驗證信改走 PKCE（同一瀏覽器點信直接登入，換裝置點信只完成驗證、需再登入一次）。

## 換網域或改服務名稱時

CORS 目前只允許單一來源，只要改了網域就得把下面幾個地方一起改掉，漏一處整站 API 都會被瀏覽器擋掉：

- Render 的 `WEB_ORIGIN`（只填 origin，不要帶 `/FairBite` 路徑）
- `web/.env.production` 的 `VITE_API_URL`（如果後端網域也改了）
- 如果前端從 GitHub Pages 的 project site 改成獨立 root 網域，要一起調整 `web/public/404.html` 推導 base path 的邏輯（目前假設第一段路徑是 repo 名稱，在 root 網域下會把 `/room/abc` 誤判成 base 而無限轉址）
- `web/index.html` 的 `og:image`（寫死了目前的 Pages 絕對網址，漏改只會讓 LINE 等地方的連結預覽圖破掉）
