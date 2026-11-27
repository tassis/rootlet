# Independent Preparation Updates Maintenance Plan

**Goal:** 準備進度獨立通知及讀取，同一步驟連續數值更新最多每秒一次，不再為百分比抓 runtime。
**Current Risk:** 中高；trailing timer、完成／重試／清除與重啟可能競態，不能讓舊進度回填或限流生命週期。
**Approach:** 使用者已明確選擇獨立進度通道。既有單一 SSE 加 preparation domain，新增唯讀 GET /api/v1/instance/preparation；保留 Runtime.preparation API 相容欄位，但 UI 僅讀獨立 store。後端準備資源擁有一個1秒 trailing timer，數值即時記錄，邊界即時通知；不新增 framework、依賴或第二條 EventSource。
**Verification Strategy:** Go synctest／race 驗通知頻率、最後值、邊界及 timer cleanup；HTTP 驗獨立讀取／epoch／OpenAPI；Node 驗四 domain 的 isolation/retry/epoch；真 browser 驗進度事件不觸發 runtime GET、過期 runtime 不回填進度、重連／重啟及既有回歸。
**Parent Mission:** None；product-foundation 保持 paused。
**Parent Phase:** N/A；已完成 SSE maintenance 的使用者核准 follow-up。

---

**Execution State:** `.ramblings/checklists/2026-11-27-preparation-updates.yaml`
**Baseline:** HEAD33020ce，保留全部未提交 SSE 實作及 artifacts；前輪 completed 是當時驗收，不覆寫歷史。
**Accepted Follow-up:** 本計畫取代前輪固定三 domain 的範圍約束，增加第四個 preparation domain；仍只有一條 EventSource。1Hz 限制針對同一步驟的連續數值通知，不限制手動 Refresh、失敗重試或立即的生命週期邊界。

## Task 1: Backend progress domain and limiter
- Modify `internal/lifecycle/{updates,manager,preparation_progress}.go`、`internal/httpapi/{events,lifecycle}.go`；extend `internal/lifecycle/updates_test.go`、create `internal/lifecycle/preparation_updates_test.go`、extend `internal/httpapi/{events,lifecycle}_test.go`。
- 增加 preparation bit／snapshot GET（empty 用明確 null），唯讀無 store/provider/network I/O；epoch/no-cache/OpenAPI 同步。
- 只 Completed/Total/Percent 的同一步驟變更最多1Hz；state/action/step/attempt 與成功／失敗立即。Timer 只送 invalidation，不持 Manager.mu publish，不保留舊 snapshot；terminal/reset/close 取消並 fence callback。窄 publication gate（gate→mu）將 progress mutation／publish 與 callback 序列化，封住 validation 後才遇 reset 的窗口。
- `go test ./internal/lifecycle ./internal/httpapi -count=1`；synctest 驗100個 burst、1秒最後值、無後續 producer 仍 trailing、terminal/new attempt/reset/close 無晚通知及正常 Runtime 通知不延遲。

## Task 2: Independent frontend progress reads
- Modify `web/src/lib/{live-updates.js,rootlet.ts,api/rootlet.ts}`、`web/src/routes/+layout.svelte`、`web/src/lib/components/{ConsolePanel,PreparationPreviewDialog}.svelte`；extend `web/test/{live-updates,api-client,live-updates-browser}.test.js`。
- 四 domain 使用既有獨立 pending/retry／epoch fencing，layout progress reader 也保留 manual coalescing、decode 後 scope 檢查。Runtime 回覆不更新 progress；新 epoch 清獨立進度。Prepare/action 完成、manual/focus/fallback 重同步包含 progress。
- Prepare／Start 邊界另遞增 progress read generation 並清除顯示；開始時以最後觀察的 attempt+1 拒絕舊 attempt，POST 結束再 fence 舊 GET 後讀 terminal。最終快照失敗不能保留 running 百分比或把讀取重試變成 POST 重送。
- MCP docs before Svelte edits，三 changed Svelte autofixer clean；`npm test && npm run check && npm run build`。
- 真 browser 以明確 preparation response/event fixture 驗 UI 與 request isolation，backend 真 measured-byte fixture／synctest 證明限流，不把 browser fixture 當真 Minecraft download。

## Task 3: Integrated acceptance
- `make test`、`go vet ./...`、`go test -race ./internal/lifecycle ./internal/httpapi ./internal/app ./internal/cli ./internal/integration ./internal/rcon -count=1 -timeout=90s`。
- 最新 SPA build 後 `go build -o /tmp/opencode/rootlet-live-updates ./cmd/rootlet`；跑 existing live/editor/import/onboarding browser suites（ROOTLET_*_BINARY，ROOTLET_BROWSER_ARGS=--no-sandbox）。只用 owned roots/processes/sessions 並確認 offline/no PID／await exit。
- 獨立審查 timer ownership、stale progress 與 domain isolation；更新 checklist 真實結果及限制，`git diff --check`，不 commit/push/deploy。
- 舊 restart browser fixture 的 SSE-first gate 須涵蓋四個 epoch-bearing snapshot endpoints；否則新 progress GET 會合法先辨識新 process，不能把正常 HTTP-first 恢復誤當 native reconnect 故障。
- 無 browser automation 時以 owned fixture DevTools 記 progress GET 次數、runtime 無連動、完成／失敗及重連；無法證明保持未完成，不用 default skips 取代。

## Resume
讀同名 checklist 選第一個 dependencies 已完成的 runnable task。進度以 checklist 為準；此 plan 不恢復 paused mission、不改 setup/identity/CAS/process ownership 或持久化格式。
