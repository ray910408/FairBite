# PR #22 審查修復與驗證紀錄（2026-09-20）

這份紀錄整理 PR #22（房間待確認、改地點與訪客入房）在 CI 與 Code Review 期間修掉的所有問題與驗證結果。

## 初期 CI 與首輪審查修復

### 1. DB CI：`rls_test.sql` 預期欄位矩陣缺漏
- **原因**：新增改地點與版本欄位後，`rls_test.sql` 的預期集合漏了合法的 `location_change_votes` SELECT，以及 `rooms` 的 `draw_version`、`search_version` SELECT。
- **修法**：補齊預期欄位清單，維持禁止直寫、非成員隔離與欄位讀取限制等既有斷言。
- **驗證**：`supabase test db supabase/tests/rls_test.sql` 61/61 通過；另修正 `relocation_test.sql` 未限定測試房間導致在非空資料庫誤算他房票數的問題。

### 2. Web CI 與加入前離席錯誤處理
- **原因**：`JoinPage` 測試在 import 階段初始化了真實 Supabase client，CI 沒帶本機 `.env` 直接失敗；另加入前呼叫離席失敗時原本會被吞掉。
- **修法**：測試改為明確 mock 外部 client；`leaveRooms` 保留 5 秒逾時與 single-flight，改把 HTTP／網路／逾時錯誤往外拋（首頁維持 best-effort），加入流程若離席失敗則留在確認框並顯示錯誤，不繼續入房。

### 3. 待確認結果同步
- **原因**：`confirm` 或 `redraw` 成功後若 Realtime 暫時中斷，畫面還停在舊版本，可能誤送舊版操作。
- **修法**：成功後等待 `refetch` 完成前維持按鈕 busy 狀態；API 失敗不重抓，成功但重抓失敗時提示重新整理，不把已成功的動作誤報成失敗。
- **驗證**：`RoomPage` 46/46 測試通過（含延遲重載、錯誤與防連點）。

### 4. 訪客升級更正 Email 與狀態檢查
- **原因**：尚未驗證完成前，使用者輸入錯 Email 無法更正，且密碼設定表單的顯示條件不夠嚴謹。
- **修法**：只有目前 Email 已確認且符合本 UID 升級標記時才允許設定密碼（送出時重讀 session 核對）；未完成前可更正 Email 並保留原 UID。資料庫在同一筆 SQL 鎖定 Auth user 並核對升級資格，新增 `20260920000100_guest_upgrade_email_correction.sql` 確保 `is_anonymous` 被清除後，尚未完成的票據仍受 trigger 保護。
- **驗證**：`AuthPage` 60/60、真實 DB 測試、pgTAP 與真實 Auth 更正 Email／收信／設密碼／建房全流程通過。

## 後續審查逐項修復

### 5. 帳號切換確認框內看不到錯誤訊息
- **原因**：確認框開啟時背景主表單設為 `inert`，錯誤訊息原本掛在主表單上，導致確認框內沒有回饋。
- **修法**：確認框開啟時將錯誤訊息顯示在框內，主表單不重複顯示；取消框後回到表單仍看得到錯誤。
- **驗證**：補上離席與登入失敗四項回歸測試，`AuthPage` 64/64 通過。

### 6. 首頁誤讓未完成升級的訪客看到建房按鈕
- **原因**：GoTrue 清除匿名旗標後，帳號可能還在等收驗證信或設密碼，首頁只看 `is_anonymous` 會提早露出建房按鈕。
- **修法**：`HomePage` 同時檢查目前 UID 的升級標記，還沒完成前仍歸類為訪客、導向註冊入口，不放寬資料庫建房權限。
- **驗證**：補上匿名、未完成升級、正式會員三組測試，`HomePage` 42/42 通過。

### 7. 搜尋提前返回（422／502）未檢查地點快照漂移
- **原因**：零候選（422）與外部 API 失敗無快取（502）會比原本 `freeze` 裡的快照檢查早一步返回，搜尋期間若地點已換輪次可能回錯狀態碼。
- **修法**：兩個提前返回點改為先重讀 `search_version` 與圓心，有變動回 `409`、查詢失敗回 `500`，不增加額外 Places 呼叫。
- **驗證**：補上六個空結果與 provider 失敗情境的 DB 回歸測試，完整 Go 測試通過。

### 8. 首頁身分查詢尚未完成或失敗時預設顯示建房
- **原因**：原本初始狀態與 catch 都設 `isGuest = false`，查詢中、Auth 失敗或讀取 storage 例外都會露出建房介面。
- **修法**：狀態改為 `checking` / `guest` / `member` / `error` 四態，只有查詢成功且確認為正式會員才顯示建房；失敗時就地顯示錯誤與重試按鈕。
- **驗證**：`HomePage` 48 項測試全數通過。

### 9. `resolve_room_invite` 繞過邀請碼限流
- **原因**：原本只查不寫的 `SECURITY DEFINER` resolver 沒有套用 `join_room` 的每分鐘 10 次邀請嘗試限制，可能被拿來列舉邀請碼。
- **修法**：新增 `20260920000200_invite_resolution_throttle.sql`，讓 `resolve_room_invite` 改用與 `join_room` 相同的 UID advisory lock 與 `join_attempts` 額度（有效、無效、非準備階段都計數，一次查詢後加入共耗 2 次）；前端 `JoinPage` 碰到限流改顯示「嘗試過於頻繁，請稍後再試」。
- **驗證**：`JoinPage` 8/8、pgTAP 8 個測試檔共 160 項斷言全數通過。

### 10. QR code 入房漏套預設料理偏好
- **原因**：從首頁入房會自動帶入 `applyDefaultPrefs`，但 QR 入房直接導頁跳過了這一步。
- **修法**：把 `applyDefaultPrefs` 抽到 `web/src/lib/defaultPrefs.ts`，首頁與 QR 新入房共用（已在房內回房時不重套）。
- **驗證**：`JoinPage` 與 `HomePage` 58 項測試通過。

### 11. 訪客升級送出 Email 後回應遺失，無法恢復升級流程
- **原因**：原本等 `updateUser` 回傳後才寫本機升級標記，若網路斷掉或關頁，重開就不知道這組 UID 正在升級。
- **修法**：通過後端 Email 驗證後先寫入本機目標 Email 標記，再呼叫 `updateUser`；若本機寫入就失敗則不啟動 Auth 更新。
- **驗證**：`AuthPage` 66/66 通過。

### 12. 候選列表晚到時轉盤卡住不動
- **原因**：`Wheel` 在 `winner` 尚未出現在候選陣列時提前返回，但 `useEffect` 只依賴 `winnerId`，候選補回來後動畫不會重啟。
- **修法**：將 `winnerPresent` 加入 effect 依賴，從缺席變成出現時重新啟動轉盤，且一般候選刷新不中斷計時。
- **驗證**：新增 `Wheel` 恢復測試與不中斷計時測試，全套前端測試通過。

### 13. 切換邀請碼時，舊的非同步查詢晚到蓋掉新頁面
- **原因**：`JoinPage` 原本的 `active` 旗標只保護 `getSession`，晚到的 resolver、房籍檢查或入房回應仍會把人帶進舊房。
- **修法**：改用 `route generation` 貫穿所有非同步流程（包含訪客登入、離席確認與重試），換頁或 cleanup 時立刻讓舊代次失效。
- **驗證**：補上 6 項晚到回應與換碼回歸測試，`JoinPage` 16/16 通過。

### 14. 訪客升級過程中切到「登入既有帳號」看不到 Email 欄
- **原因**：`resumeUpgrade` 狀態連登入分頁都把 Email 欄位藏起來，導致無法改登其他帳號。
- **修法**：調整條件，登入分頁一律顯示 Email 欄；註冊續接維持原流程。
- **驗證**：`AuthPage` 67/67 通過。

### 15. `getUser` 未完成時提交升級誤走 `signUp`
- **原因**：初始載入還沒完成時 `resumeUpgrade` 預設為 `false`，已驗證升級中的 session 送出時會誤進新註冊流程。
- **修法**：送出時取得最新 session，直接依目前 UID 標記與已驗證 Email 判定升級狀態。
- **驗證**：`AuthPage` 69/69 通過。

### 16. 換地點後晚到的「準備完成」請求仍寫入成功
- **原因**：原本 RLS 只檢查房間在 `lobby`，沒有核對地點輪次，換地點同時晚到的 `ready = true` 更新仍會生效。
- **修法**：新增 `20260921000100_round_bound_readiness.sql`，改用 `set_member_ready(room_id, ready, search_version)` RPC 在房間鎖內核對輪次並撤銷直接 UPDATE `ready` 權限；前端 `ConditionsForm` 在版本變動時取消待送請求並忽略舊回應。
- **驗證**：補上 Go 雙連線併發鎖測試（驗證換地點與準備交錯）、`ConditionsForm` 25/25、`RoomPage` 46/46、完整 pgTAP 172 項斷言與兩條核心 Playwright E2E 全數通過。

### 17. 本機開發驗證信 redirect 仍指向 port 3000
- **原因**：Vite 開發伺服器已固定用 HTTPS 5173，但 `supabase/config.toml` 的 Site URL 還是舊的 3000。
- **修法**：更新為 `https://localhost:5173/#/auth`，allowlist 加入 `localhost` 與 `127.0.0.1` 的 HTTPS 5173 路徑，並同步更新 `README.md` 說明。
- **驗證**：於隔離環境實測兩個 origin 的註冊確認信，Mailpit 連結皆正確導回 HTTPS 5173 並完成驗證。

### 18. 確認定案時若候選全數失效，畫面沒有刷新回準備階段
- **原因**：後端已經把房間重設回 `lobby`，但回應 `409` 讓前端走錯誤分支而沒有重抓；若當時 Realtime 剛好中斷，畫面會卡在舊的待確認結果。
- **修法**：已提交重設回 `lobby` 的情境改與重轉一致，回傳 HTTP `200` 與 `{status: "lobby", exhausted: true}`，沿用前端成功後的 `refetch` 流程。
- **驗證**：補上後端 DB 回歸與 `RoomPage` 重抓回歸測試，完整 Go 與前端測試通過。

### 19. 套用預設偏好失敗阻斷成功入房導頁
- **原因**：`join_room` 成功後呼叫 `applyDefaultPrefs`，若 `localStorage` 被封鎖或偏好查詢失敗，例外會往外拋，讓 QR 加入頁誤報邀請失敗且卡在原頁。
- **修法**：在共用 helper 內捕捉偏好套用例外，讓這項附加動作失敗時不影響正常進房。
- **驗證**：補上 4 項 storage 與請求失敗回歸測試，`JoinPage` 20/20、完整前端 34 個測試檔共 391 項測試、TypeScript build 與 ESLint 皆通過。
