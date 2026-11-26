# Onboarding and Lifecycle Boundary Brief

## Goal
界定 onboarding 與生命週期的責任；使用者確認現有完成後流程與跳轉已足夠，本次不修改。

## Latest Scope Decision
使用者在可行性評估後確認：目前 onboarding 做完後的流程跳轉已足夠。保留現況，不新增 Done 畫面、不重做導航、不因本次架構重構移除既有後續引導。以下原提案與評估保留為討論背景，不能作為 UI 變更的實作授權。後續聚焦 lifecycle.Manager、provider 與 runtime 的後端責任；不將精靈頁面流程搬入 Manager。

## Context
後端正在拆分 app、HTTP、設定儲存、provider 與 lifecycle；本次僅記錄 onboarding 的設計決定，不執行 UI 或後端變更。

## Assumptions
Console 是主頁面，提供 Start 操作。

## Scope
首次引導的完成行為，以及引導與啟動的責任邊界。

## Non-goals
不新增獨立 OnboardingManager，不將精靈頁面流程放入 lifecycle.Manager。

## Constraints
設定檔保持本機權威；API 不能因略過精靈而繞過啟動檢查。不將既有 cutover 暫停項目視為完成。

## Chosen Direction
- 使用者已確定：onboarding 最後只提供 Done，完成後回到 Console；由使用者自行按 Console 上的 Start。
- Done 不自動啟動，也不因導覽完成而隱含呼叫 Prepare 或安裝流程。
- 前端負責引導與導覽；設定儲存仍經後端明確操作。畫面不得在必要設定儲存失敗時宣告完成。
- lifecycle.Manager 不依賴精靈完成旗標，Start 依當下設定、provider 與 runtime 重新檢查條件。
- 引導完成不代表程序已啟動，也不代表所有啟動條件已滿足；尚缺條件由 Console 呈現。

## Alternatives Considered
- 精靈最後提供啟動：不採用，啟動集中在 Console。
- 由 Manager 保存與推進精靈步驟：不採用，避免將 UI 流程混入程序生命週期。

## Open Questions
哪些設定必須在 Done 前儲存、哪些啟動條件留給 Console 提示，仍需逐項確認；不以 Done 代表 EULA 同意或下載授權。

## Next Step
後續後端架構計畫保留既有 onboarding 行為與 API 契約；不將 UI 流程調整列為後端拆分的前置任務。

## Feasibility Assessment

結論：Done 僅代表設定完成可行，不需要先執行 Prepare。以下為實作建議與證據，不代表所有介面設計已獲確認。

- 現有 `internal/minecraft/configuration.go:BootstrapInstance` 儲存設定並回傳 readiness，不啟動程序。`internal/minecraft/instance.go` 已能同時表達 configuration valid、initialization ready、setup pending；其中 ready 的語意必須在 UI 區分。
- 前端現有完成 callback 仍接到 EULA → RCON → preparation 引導。要符合 Done → Console，必須移除這條自動串接；不是只換按鈕文字。
- 現有 Console 有 readiness 操作，Start 對可自動準備的 managed 服務不要求 Launch.ready。EULA 未接受或 preparation plan blocked 時仍會禁用；必須維持可見且可操作的原因提示。RCON 是選用能力。
- Done 不能隱含 Prepare；但明確按 Start 可以沿用既有準備流程，包括 auto Java 的必要安裝。兩個動作要分開說明，不應將所有 pending 都當成永久禁止 Start 的理由。
- `refreshInstance` 自行攔截錯誤，onboarding 等待它不代表取得新快照。寫入成功但刷新失敗須標為「已儲存，狀態更新失敗」，不可要求重做首次 Bootstrap；Done 不得依據舊快照重新引導。
- lifecycle.Manager 應持有操作 gate 與程序所有權；設定操作仍需參與相同互斥契約，不能拆到 serverconfig 後失去執行中的修改限制。provider 不能自行接管長期 server 程序；runtime 不應在唯讀盤點時安裝。
- 安裝階段也會產生子程序，不只是最終 Start。分層時須保留 verified staging、程序樹清理、取消與 revision 條件提交；不需為此先引入泛用工作流或外掛 registry。

驗證：2026-11-25，相關 Go 測試（明確採用、本機 Java 選擇、pending deployment、準備與啟動、停止快照、同時啟動互斥）通過；`npm test` 共 26 項通過。既有測試尚未證明 Done 導航及其無副作用；本輪未做瀏覽器驗證，也未改動產品程式碼。

後續驗收須涵蓋：Done 不呼叫 Prepare/Start/Install；重新整理不再次首次設定；設定已寫入但 refresh 失敗可恢復；未接受 EULA 可由 Console 修復；managed pending 可由 Start 準備後啟動；Java 明確選擇失效不被靜默替換；取消或啟動失敗不留下冒稱完成的狀態或未回收的子程序。
