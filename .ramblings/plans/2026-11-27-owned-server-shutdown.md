# Owned Server Graceful Shutdown Maintenance Plan

**Goal:** Rootlet 結束時先停止並等待自己持有的遊戲 process，再關閉共用 Console；不停止外部 RCON-only server。
**Current Risk:** 高；已接收的 Start 可能在 shutdown 後才產生 PID，Stop 只送請求不等退出，stdin/RCON 可能阻塞，固定10秒 HTTP budget 不能取代設定的遊戲停止期限。
**Approach:** 使用者已明確選擇「關閉時先停遊戲服務」，取代前輪結束保留遊戲的政策。既有 Application.Close 統一為完整關閉：seal/停觀測與SSE、drain已接收HTTP actions、按既有stop policy停止owned process並等Wait/ownership cleanup、最後close shared Console；不增加第二個競爭的terminal API。HTTP drain一般仍最多10秒；遊戲使用configured stop timeout及最多5秒強制回收，不增加另一套安裝／process ownership架構。
**Verification Strategy:** 實際owned POSIX fixtures驗 stdin／TERM graceful、忽略停止後force、已在停止／自然退出、no PID／外部RCON、不讀stdin；可控HTTP gate驗late Start與Console關閉順序；Go race／全套make及隔離binary SIGINT/SIGTERM smoke。
**Parent Mission:** None；product-foundation保持paused。
**Parent Phase:** N/A；前輪SSE／preparation均已驗收的核准follow-up。

---

**Execution State:** `.ramblings/checklists/2026-11-27-owned-server-shutdown.yaml`
**Baseline:** HEAD33020ce，保留全部既有未提交SSE／progress修改。不操作使用者現有服務；只用owned throwaway roots/processes。

## Task 1: Owned stop and actual exit wait
- Read `internal/process/{execution,execution_unix,execution_windows}.go`；modify `internal/lifecycle/manager.go`，create `internal/lifecycle/shutdown.go`、`internal/lifecycle/shutdown_test.go`。
- 每個成功啟動的owned handle提供Manager-owned completion channel，僅既有Wait goroutine執行Wait，channel在reap／staging cleanup／最終狀態處理後關閉。
- Completion record與handle一起發布且保留到下次launch；即使PID已清空仍須join尚未完成的final cleanup。Force時也關閉捕捉的stdin，以免signal失敗後write永遠卡住。
- Shutdown僅捕捉owned handle，無PID立即成功，不透過RCON推斷ownership；沿用Stop的RCON優先／stdin／terminate／kill政策。已stopping只join，不重送command；configured deadline／caller取消可force同一handle，最多5秒等回收。Timer callback結束後才能返回，不留阻塞stdin／晚kill。
- 正常HTTP Stop語意保留；Shutdown使用同一私有dispatch但不另排正常killAfter watchdog，由shutdown自己的deadline管理。完成回收但需force必須回報原因，無法確認回收不可宣稱成功／關Console。
- `go test -race ./internal/lifecycle -run 'Test(Shutdown|Stop)' -count=1 -timeout=45s`；驗真process marker／exit、RCON不被提前Close、超時／取消／retry／blocked stdin。

## Task 2: Application/CLI shutdown ordering
- Modify `internal/app/app.go`、`internal/cli/root.go`，extend `internal/app/shutdown_test.go`、`internal/cli/server_test.go`；update `README.md` 的操作行為說明。
- 抽既有admission drain為可重用步驟；Close先drain再停owned process再關Console，並序列化並行Close。SIGINT與SIGTERM都處理，Serve錯誤同cleanup。審查指出兩個terminal API會競爭Console，因此收斂為修改既有Close；更新舊政策測試而非保留互相矛盾的行為。
- HTTP10秒budget仍80percent graceful／剩餘force-close及drain；只有成功drain後才能停止game，封住late Start。遊戲停止使用獨立policy期限，不被HTTP剩餘秒數切掉；caller明確deadline仍受尊重。回收未完成不得提前close shared Console，允許retry。
- Signal cleanup context忽略已發生的取消，但保留command原始deadline；caller已取消／deadline已到而forced HTTP關閉後，另給最多5秒drain cancellation，之後game立即force並最多5秒reap。一般HTTP drain未完成不假稱safe cleanup，也不提前關Console。
- `go test -race ./internal/app ./internal/cli -count=1 -timeout=60s`；測late admitted Start、先offline後ConsoleClose、idempotence、並行Close、forced HTTP取消、Serve/listen失敗出口。

## Task 3: Integration and evidence
- `make test`、`go vet ./...`、`go test -race ./internal/lifecycle ./internal/app ./internal/cli ./internal/httpapi ./internal/integration ./internal/rcon -count=1 -timeout=90s`。
- 最新SPA build後build `/tmp/opencode/rootlet-live-updates`；用隔離root／loopback API啟動shell fixture，SIGINT／SIGTERM各驗正常stop marker、game實際退出及Rootlet退出。無真Minecraft／Windows執行證據不宣稱。
- 實際binary入口為 `ROOTLET_SHUTDOWN_BINARY=/tmp/opencode/rootlet-live-updates go test -race ./internal/cli -run TestBinarySignalsStopOwnedGameBeforeRootletExit -count=3 -v -timeout=45s`。每輪驗SIGINT、SIGTERM、SIGTERM忽略stop後force，逐一檢查stop marker／PID已回收／listener已關閉；預設Go測試skip不當作signal證據。
- 獨立審查deadline/ownership/drain與stop dispatch race；清理owned資源、`git diff --check`及checklist writeback；不commit/push/deploy。
- 若無POSIX automation，至少以可用owned平台fixture實際檢查stop command／exit順序；無法證明則保持未完成，不用單純Stop回200代替reap證據。

## Resume
讀同名checklist選第一個dependencies已完成的runnable task。歷史Close不停止game的政策已由使用者選擇取代；新Close／CLI Shutdown政策以本plan為準，不改identity/CAS／持久化格式／外部server stop權限。
