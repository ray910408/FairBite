# 待辦清單（TODOS）

這裡只列目前還沒結案的項目；已經處理完的歷史項目放在 `docs/todos-archive.md`。

## 搜尋、評分與資料來源

- **Google 假日／特別營業時間與 30 天快取衝突**
  `currentOpeningHours` 屬於特定日期的營業資訊，和現有 30 天快取策略衝突。目前接受使用 `regularOpeningHours` 在國定假日時可能產生的誤差；未來要支援假日營業時間，需要另外設計短效快取。
- **晚餐與其他時段的菜系加成**
  `hotpot` 已經有真實的 Google 類型映射，前置條件算滿足，但要不要替晚餐等時段打開對應的菜系加成仍是獨立的產品決定（相關備註在 `server/internal/weights/weights.go`）。
- **無名店的連鎖去重碰撞**
  如果店家缺少 `displayName`，`chainKey("")` 會把它們通通合併成同一家。Google Places 回傳缺店名的機率很低，但修起來很簡單：key 為空時跳過合併即可。
- **舊飲食禁忌清理（ADR-0001 Stage B2）**
  Stage B1（前端只寫 `vegetarian`、後端安全忽略舊值）已完成。等正式環境確認前端不再寫入舊值、後端相容運作無虞後，再補上資料庫的清理與 constraint 收緊。
- **`western` 跨區查詢誤命中比例待量化**
  搜「西式料理」時，Google Text Search 有時會把泰式餐酒館或陝西餐館也抓回來並掛上 `western` 查詢命中。早期抽樣的支持率只有 27%，但那次數據混雜了 `western_restaurant`／`european_restaurant` 尚未映射的問題（現已修正）。後續需重跑一次抽樣量化真正的跨區誤命中率，超過 10% 再補攔截規則，未達門檻就維持現狀。
- **`light_meal` 25% 支持率（記錄決策：不修）**
  Google 本身沒有對應「輕食」的類型，靠查詢命中補齊正好是 ADR-0006 原本的用途。抽樣中像「沐莛輕食」「參食健康餐盒」都正確命中，只有少數早餐店會順便被算進來，影響很小，留紀錄以免日後重複調查。
- **開啟菜系過濾時，純素食店可能被菜系條件排除（已知取捨）**
  當房主打開菜系過濾時，只有 `vegetarian_friendly` 標籤的純素食店如果不符合任何成員的料理偏好（`cuisines`），會因菜系不符被排除，素食成員較容易碰到無候選（422）。這符合 ADR-0001 寧可少給也不誤放的原則；如果要改，必須連同 ADR-0006 的命中定義一起重評。
- **上線順序提醒：清理類 migration 要晚於新版後端**
  像 `0023_purge_svf_vegetarian_tags.sql`、`0024_remap_cuisine_tags_after_type_census.sql` 這類清理快取標籤的腳本，必須等新版 Go binary 先上線後才能跑，否則舊程式會把舊標籤寫回去。因為目前 `deploy-pages.yml` 固定走 DB → API → Web，以後遇到同類型腳本要拆成兩個 PR（先合程式、確認 `deploy-api` 綠燈，再合 migration），詳見 `docs/deploy.md`。兩支腳本本身都冪等，真跑反了補跑一次即可。

## 正式上線與營運防護

- **Google Places 歸因 Logo 最後確認**
  目前前端已經依 `place_id` 自動幫 Google 來源餐廳顯示文字歸因，正式對外上線前再對照當時最新版的 Google 品牌規範確認 Logo 資產與排版。
- **Places API 費用防線（帳務警報 + 評估 cache-first）**
  每次搜尋都會觸發 Nearby / Text Search 的計費呼叫。個人試用成本極低，但公開開放前應先在 GCP 設定帳務預算警報與每日上限（零程式碼改動）；是否要做「快取夠新夠密就跳過外部查詢」的 cache-first 策略，因為牽涉到區域覆蓋與營業時間新鮮度判斷，留待正式營運時再評估。
- **升級 Supabase CLI 前先檢查 `20260905000300_private_scoring_snapshots.sql`**
  該檔第 7 行的 `lock table` 沒有包在交易區塊內。目前 CI 與部署流程釘在 CLI 2.113.0 可正常執行，但在較新版 CLI（2.119）從頭重跑 migrations 時會報 `LOCK TABLE can only be used in transaction blocks`。要升級 workflow 裡的 CLI 版本前，先確認處理方式且確保不會觸發正式站重套既有 migration。

## 前端細節與已知小問題

- **`vote` 回應裡的 `vetoes_remaining` 目前前端沒拿來用**
  前端現在是由本機票列自己推算剩餘否決額度；在多分頁或 Realtime 暫斷的瞬間可能短暫落後。現行做法是投票成功後靠 Realtime 與重抓對齊（見 ADR-0003），若未來真的有人回報異常再改吃回應欄位。
- **LocationPicker 錯誤處理補完（`web/src/components/LocationPicker.tsx`）**
  三個小項目可以一起收掉：Leaflet 動態載入加 `.catch`（現在載入失敗會只剩灰框）、地點搜尋逾時或離線錯誤改成中文提示、錯誤訊息補上 `role="alert"`。
- **時／分下拉選單重複程式碼**
  目前兩個頁面各有一段約 18 行的時間選擇 JSX，等出現第三處再抽共用元件。
- **邀請碼錯誤橫幅不會自動清除**
  在首頁輸入錯誤邀請碼顯示「房間不存在或已開始」後，這條提示會一直掛著直到換頁，就算後面展開簡易轉盤或做別的操作還在。
- **登入與註冊分頁切換會帶走密碼欄**
  切分頁保留 Email 很合理，但把剛打的密碼也帶過去，容易讓使用者不小心用錯密碼註冊新帳號。
- **`useRoom` 在查詢失敗時保留舊的 `room` 物件**
  `useRoom.ts` 只有在 `rooms` 查詢成功時才覆寫 state，失敗時只亮 `loadError`、保留舊快照。離席確認已經改在開啟當下重查，不吃舊資料；其餘用到 `room.status` 的動作都會由後端再驗一次，風險不高。日後如果前端有不可逆的本地判斷要靠 `room.status`，需先補 `roomStale` 旗標或改重查。
- **離席確認框還沒有完整 focus trap**
  目前已用 `inert` 鎖住背景，不會誤觸或被 Tab 選到，但按 Tab 跳到瀏覽器網址列再繞回來時焦點會落在框外。要做到完整的 top-layer 行為得改用原生 `<dialog showModal>`，但要重做遮罩與動畫。
- **多房籍清單排序未固定**
  `room_members` 查詢目前沒加 `ORDER BY`，同房資料仍會正確合併，但同時有多間房時在確認框裡的排列順序跟著 PostgREST 回傳走，加個 `.order('room_id')` 就能固定。
- **離席確認框在跨分頁競態下可能漏顯示新房（已評估，暫不修）**
  開著首頁離席確認框的同時在另一個分頁建了新房，確認框裡不會列到那間新房，按下確認送 `/api/leave` 會把兩間一起退掉。因 ADR-0007 已決定在個人規模下不做跨分頁互斥，先不處理；如果之後使用情境轉為常態多分頁再一起重評。
- **封鎖網站資料（storage）與加入頁的三個邊界問題**
  - `AuthPage` 的 `applyUser` 在 `setUser` 之後讀取升級標記，若 `localStorage` 被封鎖拋錯會被 `refreshUser` 的 `.catch` 吞掉，後面的升級狀態與模式就沒套上。
  - `GuestRegistrationPrompt` 點「註冊並保留紀錄」時直接呼 `sessionStorage.setItem` 沒包 `try/catch`，被封鎖時會中斷點擊處理。
  - 加入頁在同時有多間舊房籍時，確認框沿用的文案寫著「回首頁會一次全部離開」，但按鈕叫「離開並加入」；另外送出中（`busy`）時，「取消並回原房」和各房的回房按鈕還可點擊。

## 測試覆蓋缺口

### 既有待補項目（沿用早期編號，方便對照程式註解）

- **#4**：`NewVerifier` 檢查 `len(secret) < 32` 拒絕啟動的分支尚無測試。
- **#6**：`handle_new_user` 仍留著預設的 `EXECUTE TO PUBLIC`（它是 trigger 函式無法直接呼叫，只是權限風格不一致）。
- **#7**：pgTAP 的 grant 檢查目前只比對 `grantee = 'authenticated'`，若有人誤授權給 `PUBLIC` 不會在這條抓出來。
- **#8**：`MinutesUntilClose` 回傳 `-1`（未營業）的路徑無獨立測試。
- **#9**：引擎正向保留路徑（帶 `vegetarian_friendly` 保留、雙重衝突標籤合併為同一 `kind` 與兩條理由）缺單元測試。
- **#10**：抽選缺少「打亂輸入順序仍抽出同一家」的回歸測試。
- **#11**：並發呼叫 `draw` 的狀態衝突尚未有真實併發測試。
- **#12**：空陣列 `[]` 與 `null` 序列化的合約斷言尚未補齊。
- **#13**：`createRoom` 直接把後端原始錯誤訊息往外透傳，跟 `joinRoom` 的錯誤包裝方式不一致。
- **#14**：前端行為測試已完成大部分頁面的轉換，剩下少數分支尚未覆蓋：`HistoryPage` 的載入中／錯誤重試／超過 500 筆頁尾、清單列 `StarRow` 的錯誤處理、以及房內 `RatingPrompt` 的點擊寫入互動。另外 `useRoomSettingsWrites` 的部分草稿狀態與 ref 仍留在 `RoomPage`，之後可收進 hook。
- **#15**：元件 unmount 時尚未清理 debounce timer。
- **#18**：`Wheel` 裡的 `!s` 防禦分支實際上不會走到，可評估移除。

### 前端單元測試尚未守住的分支

- **`useRoom`**：移除 `live` 旗標防舊 channel 晚到 `CLOSED`、`CLOSED`/`CHANNEL_ERROR` 未把 `connected` 設回 `false`、旁表查詢出錯未計入 `loadError` 或覆寫舊 state。
- **`ConditionsForm`**：拖曳滑桿期間 debounce 沒有重新計時。
- **`StarRow`**：預覽星數與已選星數優先順序對調、重試前沒有先清掉舊錯誤。
- **`GuestRegistrationPrompt`**：註冊連結漏帶 `?mode=register`。
- **`AuthPage`**：匿名使用者切到註冊模式仍顯示顯示名稱欄、匿名使用者誤套升級標記、`applyUser` else 分支沒重設 `resume`。
- **`JoinPage`**：切換邀請碼後舊一輪晚到的錯誤蓋到新邀請上、只填空白字元的暱稱仍能送出、忙碌中仍顯示重試按鈕、換邀請時沒收掉暱稱表單。
- **`HomePage`**：輸入邀請碼加入成功後的導頁流程。

### E2E 待補情境

- **降級快取流程**：用 Playwright 自動驗證「Places API 失敗 → 改用 30 天快取 → 前端出現降級橫幅」。後端已有 Go 測試，但前端最後一哩目前還是手動測；若要自動化，需要替 Go server 加一個強制失敗的測試旗標或起第二台 server。
- **`leaveConfirmed` 一次性旗標**：單元測試已覆蓋消耗旗標與返回同一筆 history entry 不重用，但還沒有真實瀏覽器的「房內按確認 → 回首頁」E2E。
- **CI 冷啟動 Realtime 觀察**：早期偶爾遇過 `supabase start` 後首次 Realtime 訂閱超過 10 秒，現在 CI 加上暖機等待後（約 1.6–2.2 秒）已穩定通過，持續觀察幾輪沒再出問題即可結案。
