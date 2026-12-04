# 房間決策擴充與訪客入房：實作與驗證紀錄（2026-09-17）

這份紀錄整理 `feature-interview-2026-09-17.md` 四項功能的實作拆解、開發過程中遇到的關鍵問題，以及合併前的驗證結果（開發分支：`codex/room-decisions-guests`，起點 `f663ea1`）。

## 實作拆解

| 階段 | 範圍 | 重點內容 |
| --- | --- | --- |
| Task 0 | 規格與 ADR | 確認四項功能規格、更新 `CONTEXT.md`，立下 ADR-0008（待確認）與 ADR-0009（訪客身分） |
| Task 1 | 抽中待確認與重轉 | 新增 `20260917000100_pending_selection.sql`、`server/pending.go` 與前端待確認操作；支援版本鎖定、本批排除、候選耗盡回準備、只有確認後寫入同席紀錄 |
| Task 2 | 改地點表決與選點 | 新增 `20260917000200_relocation.sql`、`server/relocation.go` 與 `RelocationPanel`；處理嚴格過半、退房門檻重算、選點後重設準備，以及用 `search_version` 防止舊搜尋覆蓋新輪次 |
| Task 3 | 訪客與 QR code | 新增 `20260917000300_guest_identity.sql`、`JoinPage`、QR code 邀請、匿名登入與原 UID 升級流程；加上建房資料庫閘門、Email Regex + DNS MX 驗證與切換既有帳號的離席確認 |
| Task 4 | 候選店家頁連結 | 在 `CandidateList` 僅對可抽的 Google 來源候選顯示「在 Google Maps 查看」，保留原導航連結行為不變 |
| Task 5 | 整合與文件 | 補齊部署步驟、統一本機 Email confirmation 測試設定並執行完整 E2E 回歸 |

## 開發過程中踩到與修復的關鍵問題

1. **升級驗證儲存漏傳參數導致 503**
   在隔離環境跑真實 Auth 整合測試（`TestGuestAuthLiveIntegration`）時，`/api/auth/validate-upgrade-email` 收到 503。追查發現是 `postgresGuestAuthStore.SaveValidation` 的 `QueryRow` 漏傳了 `uid` 與 `email`，補上後即恢復正常。
2. **Supabase Auth v2.194.0 驗證信的兩步更新順序**
   修正 503 後，整合測試走到最後建房卻仍回「訪客需完成註冊後才能建立房間」。深入查看隔離環境的 GoTrue v2.194.0 行為，發現處理確認連結時會先單獨把 `is_anonymous` 改成 `false`，下一步才由 `ConfirmEmailChange` 寫入已驗證的 Email。原本的資料庫 trigger 只檢查 `old.is_anonymous`，因此漏把 `pending_confirmation` 票據轉成 `confirmed`。修正為只要還有 `pending_confirmation` 票據就持續核對精確的 UID 與 Email，同時守住驗證完成前不能建房的限制。
3. **改地點階段選點時條件表單已卸載**
   跑三瀏覽器 QR E2E 時發現，在 `relocating` 階段點「確認新地點」沒有送出請求。原因是送出前先呼叫了條件表單的 `flush`，但在 `relocating` 階段 `ConditionsForm` 已經卸載導致 `flush` 回傳 `false`。改為只在 `lobby` 階段等待條件儲存，解決問題並保留準備階段的儲存保護。
4. **AuthPage 初始 `getUser` 還沒完成就送出表單**
   後續檢視發現，如果使用者在頁面剛掛載、`getUser` 還沒回來前就快速送出登入或註冊，可能會誤判訪客身分。改為在提交當下直接讀取最新 session，並補上登入離席確認與同 UID 升級兩條回歸測試。

## 驗證結果總覽

所有整合測試都在獨立的本機隔離環境執行（Supabase API `55321`、Postgres `55322`、Mailpit `55324`、Go API `8788`、Vite `5174`），不影響原本開發資料庫與正式環境。

| 驗證項目 | 涵蓋範圍 | 結果 |
| --- | --- | --- |
| 改地點（後端＋DB） | `TestLocation*`、`TestFreeze*`、`TestHandleSearchRejectsSameCenterNewRound`、`relocation_test.sql`（8 項 pgTAP） | 通過，涵蓋 4 人嚴格過半、撤回、退房門檻重算、與抽選併發競態、同座標新輪次阻擋舊搜尋 |
| 待確認與重轉（後端＋DB） | `TestPending*`、`pending_selection_test.sql`（6 項 pgTAP） | 通過，涵蓋版本鎖定、房主限定、本批排除、候選耗盡回準備、只有確認才寫同席紀錄 |
| 訪客與升級（後端＋Auth＋DB） | `TestGuestAuthLiveIntegration`、`guest_identity_test.sql`（9 項 pgTAP） | 通過，涵蓋匿名建立、直接改 Email 被拒、API 驗證、收信確認、設密碼、同 UID 房籍與歷史保留、升級後建房 |
| 候選 Maps 連結（前端） | `maps.test.ts`、`PrivateScoring.test.tsx` | 通過，確認僅可抽 Google 店家顯示連結、URL 編碼與 fallback 正確、結果導航不帶 `origin` |
| 全套單元與建置 | 完整 `go test ./...`（搭配測試 DB）、前端 329 項測試（含 AuthPage 53 項）、`npm run build`、`npm run lint` | 通過 |
| Playwright E2E | 全部 7 項情境（含雙使用者完整定案、三瀏覽器 QR 訪客／改地點／訪客繼任／排除重轉、邀請碼輸入限制、慢搜尋離席與全否決防線） | 通過 |

> 備註：當時的本機測試沒有在本機 Auth stack 啟用上游 Before User Created HTTP hook，且 Maps 連結以 mock provider 搭配 URL 單元測試驗證；正式環境的 Auth 設定、HTTP signup hook 與實機掃碼驗證步驟統一整理在 `docs/deploy.md`。
