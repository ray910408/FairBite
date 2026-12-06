# 多人餐廳決策與公平抽選 App（初版系統設計文件）

- 初版日期：2026-08-05
- 定位：專案最初的設計藍圖與分期規劃。系統後來經歷多輪演進，現行最新規則請以 [`README.md`](../../../README.md)、[`CONTEXT.md`](../../../CONTEXT.md) 與 [`docs/adr/`](../../adr/) 為準。

> **與現行版本的差異對照**
> 這份文件保留了專案從零開始的核心架構與決策脈絡，但有幾項後來已經大幅擴充或改版：
> - **訪客免註冊入房**：初版要求入房前必須註冊；現行支援 QR code 掃碼與匿名訪客參與，只有建房與房主搜尋需正式帳號（ADR-0009）。
> - **用餐時間與出發點**：初版只支援「馬上出發」且建房當下選點；現行可預約今日／明日用餐時間（跨餐廳時區計算），且建房一鍵完成、進房後在準備階段再選出發點。
> - **房間流程**：初版只有 4 個狀態（`lobby` → `candidates` → `voting` → `decided`）；現行新增可選的**初選（`shortlisting`）**、投票期間的**改地點表決（`relocating`）**，以及**抽中待確認（`pending`）**（ADR-0008、ADR-0010）。
> - **條件與開關**：除了原本的預算、料理、素食、距離與交通外，現行多了**自訂菜系**、**Google 評分偏好**、房主**菜系過濾**與**無障礙模式**。
> - **退房與同步**：補上回首頁即離席的退房生命週期（ADR-0007），Realtime 停發 DELETE 改由 `rooms` 更新通知重抓（ADR-0011），且不再直接訂閱 `room_candidates`。
> - **部署平台**：初版規劃 Vercel + Fly.io/Railway；實際上線採用 GitHub Pages + Render + Supabase Cloud（見 `docs/deploy.md`）。

## 1. 核心理念

FairBite 不是單純的「附近餐廳清單」，也不是隨便抽一個的「隨機轉盤」，而是一套多人餐廳決策工具：把每個人的條件、當下情境（距離、天氣、營業時間）、歷史公平性與探索意願整合起來，算出**可解釋的機率**。

每家候選餐廳中選的機率是多少、為什麼被加權、降權或排除，全程對房內所有成員透明。可解釋性從第一版就是核心，而不是事後才補的附屬功能。

## 2. 核心設計取捨

| 面向 | 設計方向 |
| --- | --- |
| 平台形態 | Web 優先（React SPA），保持無原生綁定，未來有需要可用 Capacitor 包成手機 App |
| 技術棧 | React + Vite + TypeScript、Supabase（Auth / Postgres / Realtime）、Go 核心服務 |
| 即時同步 | 以 Postgres 作為唯一狀態來源，前端訂閱 Supabase Realtime `postgres_changes` 觸發重抓 |
| 讀寫分工 | 查詢與個人條件設定直接透過 Supabase（RLS 把關）；搜尋、計分、投票、抽選與所有跨列狀態轉換統一走 Go API（ADR-0003） |
| 抽選可驗證性 | 伺服器端用 `crypto/rand` 做加權隨機，並存下 `seed` 與當時的機率快照；預留日後升級 commit-reveal 的欄位結構 |
| 過敏與食材限制 | 不處理過敏原，也不靠餐廳分類猜測牛、豬等食材；只提供有正向標籤證據的「素食」（ADR-0001） |
| 歷史與群組 | 不建固定群組實體，所有跨房間歷史（近期去過、曝光、滿足度）全部掛在個人同席紀錄上（ADR-0002） |
| 餐廳資料 | 抽象成 `PlacesProvider` 介面：本機沒設金鑰時用內建 14 家模擬餐廳開發，有金鑰時切換 Google Places API (New) |
| 天氣資料 | 使用免費免金鑰的 Open-Meteo |
| 導航 | 直接開啟 Google Maps URL（帶目的地與交通方式，不指定起點），不自建地圖導航 |

## 3. 系統架構

```mermaid
flowchart TB
    SPA["React SPA（web/）"]
    subgraph SB["Supabase"]
        AUTH["Auth（帳密 / 匿名訪客 / JWT）"]
        PG["Postgres（單一狀態來源 + RLS）"]
        RT["Realtime（變更通知）"]
    end
    GO["Go API（server/）<br/>硬性過濾 + 權重計分 + 解釋 trace<br/>加權隨機抽選（crypto/rand）<br/>Google Places 與 Open-Meteo 代理快取"]
    GP["Google Places API (New) / Mock"]
    OM["Open-Meteo（天氣）"]

    SPA -- "讀寫（RLS）" --> SB
    RT -- "事件通知" --> SPA
    SPA -- "房間狀態 API + JWT" --> GO
    GO -- "service role 寫入" --> PG
    GO --> GP
    GO --> OM
```

目錄分工：
- `web/`：React + Vite + TypeScript 前端 SPA
- `server/`：Go 核心服務（評分引擎、外部 API 代理、抽選與房間狀態 API）
- `supabase/`：資料庫 migrations、RLS policies、triggers 與 pgTAP 測試

### Go API 端點（除 `/healthz` 與註冊 webhook 外，皆須帶 Supabase JWT 並由 Go 透過 JWKS 驗證身分與房籍）

| 端點 | 權限 | 用途 |
| --- | --- | --- |
| `POST /api/rooms/{id}/search` | 房主 | 查詢餐廳、硬性過濾、軟性計分並寫入候選，將房間推入 `candidates`（零候選時維持 `lobby` 並回報排除原因） |
| `POST /api/rooms/{id}/edit-conditions` | 房主 | 在開始投票前退回 `lobby`、清空候選並重設全員準備狀態 |
| `POST /api/rooms/{id}/shortlist-vote`、`pick`、`cancel-shortlist` | 成員／房主 | 初選表決、圈選 3–5 家候選與房主取消初選 |
| `POST /api/rooms/{id}/start-voting` | 房主 | 從 `candidates` 或 `shortlisting` 進入 `voting`（若有初選則同步定案落選名單） |
| `POST /api/rooms/{id}/vote` | 成員 | 單一交易處理贊成／否決／收回與即時重算（ADR-0003） |
| `POST /api/rooms/{id}/location-vote`、`location` | 成員／房主 | 投票期間的改地點表決，以及房主選定新出發點 |
| `POST /api/rooms/{id}/draw` | 房主 | 重算機率並以 `crypto/rand` 抽選，寫入版本化快照，房間進入 `pending` |
| `POST /api/rooms/{id}/confirm`、`redraw` | 房主 | 確認定案寫入同席紀錄（進入 `decided`），或本批排除後重轉（候選耗盡回 `lobby`） |
| `POST /api/leave` | 已登入者 | 退出目前房籍，視情況移交房主、重算盤面或末位刪房（ADR-0007） |
| `POST /api/auth/before-user-created`、`validate-upgrade-email` | Webhook／訪客 | 註冊與訪客升級的 Email 格式與 DNS MX 檢查 |
| `GET /healthz` | 公開 | 健康檢查與部署版本確認 |

## 4. 核心資料模型（Postgres）

| 資料表 | 關鍵欄位 | 說明 |
| --- | --- | --- |
| `profiles` | `id`、`display_name`、`default_prefs` | 使用者名稱與預設偏好（上限 4KB） |
| `rooms` | `id`、`code`、`host_id`、`status`、`center_lat/lng`、`has_location`、`exploration`、`meal_time`、`cuisine_filter`、`accessibility_mode`、`draw_version`、`search_version`、`delete_version` | 一次聚餐決策的房間；`center_*` 僅由後端讀取，前端用 `has_location` 判斷是否已選點 |
| `room_members` | `(room_id, user_id)`、`budget_max`、`cuisines`、`dietary`、`max_distance_m`、`transport`、`rating_pref`、`ready` | 每位成員的條件與準備狀態（單房上限 20 人） |
| `restaurants` | `id`、`place_id`、`name`、`cuisine_tags`、`price_level`、`lat/lng`、`address`、`opening_hours`、`time_zone`、`rating`、`wheelchair_entrance`、`source`、`fetched_at` | 餐廳快取（配合 Google 條款以 `fetched_at` 計算 30 天效期） |
| `room_candidates` | `(room_id, restaurant_id)`、`status`、`probability`、`weight_breakdown`、`exclusion_reason`、`exclusion_kinds`、`query_matches`、`batch_excluded`、`shortlist_excluded` | 該房間每家餐廳的篩選結果、機率與逐項解釋 |
| `votes` | `(room_id, user_id, restaurant_id, kind)` | 成員的 `up` 與可收回 `veto`（同店可並存，限額由 Go 控管） |
| `location_change_votes` / `shortlist_votes` / `shortlist_picks` | `(room_id, user_id, ...)` | 改地點表決、初選表決與初選圈選紀錄 |
| `draws` | `(room_id, version)`、`seed`、`winner_restaurant_id`、`probabilities`、`created_at` | 每次抽選的不可變快照，供重播與稽核 |
| `dining_history` | `id`、`user_id`、`restaurant_id`、`room_id`、`decided_at`、`rating` | 個人同席紀錄（刪房時 `room_id` 設為 `null`，紀錄永久留存） |
| `exposure_stats` | `(user_id, restaurant_id)`、`recommended_count`、`chosen_count`、`last_chosen_at` | 個人餐廳曝光與中選統計，供新店探索與曝光平衡使用 |

## 5. 決策引擎流程

1. **抓取候選**：搜尋半徑取房內所有成員 `max_distance_m` 的平均值（距離是軟性偏好，不是個人硬上限）。透過 `PlacesProvider` 取得 Nearby 與定向 Text Search 的餐廳資料並做連鎖店去重。
2. **硬性過濾**（不符即排除，每筆留下中文理由）：
   - **素食**：任一成員勾選素食時，餐廳必須具備 `vegetarian_friendly` 標籤。
   - **預算**：將最嚴格成員的 `budget_max` 對應成可接受的最高 Google `price_level`（100–200→1、300–400→2、500–800→3、900–1600→4）；超過就排除，層級 0 或未知價位保留。
   - **營業時間**：依用餐時間（馬上出發則加上最慢成員的通勤時間）換算成餐廳當地時間，未營業就排除。
   - **菜系過濾**（房主開啟時）：不符合任何成員料理偏好（含房間層 `query_matches`）就排除。
   - **無障礙模式**（房主開啟時）：Google 明確標示入口無無障礙通道就排除；沒有資料則保留。
3. **軟性計分**：每家保留的餐廳從 `1.0` 起算，逐一乘上各項倍率並寫入 `weight_breakdown`：
   - **偏好滿足**：依成員料理偏好命中率加減權（×0.6–1.5）。
   - **距離與交通**：計算從出發點到餐廳的通勤分鐘數（依各自交通方式估算），轉成 ×0.7–1.2。
   - **Google 評分偏好**：與有設定期望評分的成員平均值比較，加減權（×0.6–1.4），無評分不影響。
   - **即將打烊**：預計抵達後不到 45 分鐘打烊則降權（×0.6）。
   - **投票加成**：每張贊成票 +10%；否決則直接移出轉盤（投票期間可收回）。
   - **近期去過**：依房內 14 天內吃過該店的成員比例線性降權（全員最重 ×0.3），15–30 天減半計算。
   - **曝光與新店**：結合 `chosen_count` 與 `recommended_count` 平衡常去店家與沒吃過的新店。
   - **天氣與時段**：下雨時對步行較遠的方案降權；符合時段的菜系給予小幅加成。
   - **成員公平**：對近期滿足度 EMA 較低的成員，放大他的偏好權重。
4. **選店方向（探索檔位）**：`rooms.exploration` 三段設定（常去的店／都可以／多試新店）直接調整近期懲罰與新店加成的參數，不是獨立的第二套演算法。
5. **正規化與抽選**：計算 `p_i = score_i / Σscore` 作為轉盤上的真實機率。投票或退房時在同一交易內重算；抽選時用 `crypto/rand` 抽樣並保存 `seed` 與機率快照。
6. **解釋輸出範例**：

```json
[
  {"factor": "preference", "mult": 1.3, "reason": "3/4 位成員偏好日式"},
  {"factor": "distance",   "mult": 0.9, "reason": "平均交通約 12 分鐘（最慢 12 分鐘，步行）"},
  {"factor": "recency",    "mult": 0.7, "reason": "2/4 位成員 22 天前吃過"}
]
```

所有倍率、金額換算、時間門檻與 EMA 係數都集中在 `server/internal/weights/weights.go`。

## 6. 房間狀態機（現行完整流程）

```mermaid
stateDiagram-v2
    [*] --> lobby
    lobby --> candidates: 搜尋成功
    candidates --> lobby: 房主修改條件
    candidates --> shortlisting: 初選表決過半
    shortlisting --> candidates: 房主取消初選
    candidates --> voting: 房主開始投票
    shortlisting --> voting: 全員圈滿 3 家後開始投票
    voting --> relocating: 改地點表決過半
    relocating --> lobby: 房主選好新出發點
    voting --> pending: 房主啟動轉盤
    pending --> pending: 排除結果並重轉
    pending --> lobby: 候選全數耗盡
    pending --> decided: 房主確認定案
```

## 7. 安全與錯誤處理重點

- **權限邊界**：Supabase Auth 負責密碼與匿名身分；RLS 限制只有同房成員可讀房間資料；所有改變房間狀態的寫入都由 Go API 驗證 JWT 與房籍後以 service role 執行；API 金鑰與資料庫連線字串只存在後端環境變數。
- **限流與配額**：Go API 設有 per-user token bucket 限流；建房、邀請碼嘗試、搜尋次數與付費 Google Places 呼叫皆有資料庫層級配額控管。
- **常見異常處理**：
  - Google Places 呼叫失敗時自動改用快取資料，並在畫面顯示降級提示。
  - 硬性過濾後零候選時停留在 `lobby`，列出排除原因統計，方便大家放寬條件。
  - 所有候選都被否決時擋住抽選，提醒成員收回否決。
  - 狀態切換與抽選連點由資料庫列鎖與版本號把關，避免重複定案或舊畫面覆蓋新狀態。

## 8. 分期回顧

專案當初分成三個階段推進，目前三期核心功能及後續互動擴充（退房制、初選、改地點、待確認重轉、訪客 QR code、無障礙模式、評分偏好與自訂菜系）皆已實作完成：

- **Phase 1**：註冊登入、建房與邀請碼加入、個人條件、硬性過濾與基本權重、伺服器抽選、轉盤與加減權說明、Google Maps 導航。
- **Phase 2**：投票與可收回否決、交易內即時重算、選店方向、接入真實 Google Places API、交通時間估算、同席紀錄與近期去過降權。
- **Phase 3**：天氣與時段因素、曝光平衡與新店加成、滿足度 EMA 與餐後評分、成員公平校正、個人足跡頁與口味建議。
