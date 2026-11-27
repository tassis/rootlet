# Live Updates via SSE Brief

## Goal

讓 Console、執行狀態、玩家清單與準備進度更即時，減少瀏覽器固定空查詢及多分頁重複觸發觀測；保留斷線恢復、設定 revision 與未儲存草稿的安全邊界。

## Context

- 使用者已接受「SSE 推播＋HTTP 快照與操作、後端統一 RCON 輪詢」的方向。本 brief 記錄設計共識，不代表已核准實作或已完成驗證。
- `web/src/routes/+layout.svelte:425–441` 目前在頁面可見時每 2 秒抓 runtime 與增量 logs，每 30 秒抓 Instance/readiness；後者尚未依頁面可見性暫停。focus、visibility 與操作完成也會觸發刷新。
- `web/src/routes/+layout.svelte:125–205` 已有 instance/runtime 請求合併，以及 logs cursor、generation 與有界補抓；不是每次完整下載 logs。
- `internal/httpapi/lifecycle.go:42–44` 的 runtime GET 會呼叫 `Manager.Refresh()`；`internal/lifecycle/console.go` 以 1.5 秒時間門檻限制 RCON 查詢，但觀測仍由讀取請求帶動。
- `internal/provider/minecraft/console.go` 透過 RCON `list` 取得玩家資訊；SSE 不會讓遊戲伺服器自動提供玩家事件。
- `internal/lifecycle/manager.go` 已有記憶體 log buffer、cursor、批次與 reset 語意；目前沒有 SSE/WebSocket transport。
- 最近的 frontend state cleanup 已修正 stale reads、dirty callbacks 與延遲 save ACK；新 transport 不可繞過這些保護。
- Product Foundation mission 保持 paused；本輪是獨立改善方向，不恢復 Instance Declaration Cutover 的 deferred 工作。

## Assumptions

- 一個 Rootlet process 管理一個 root／owned process，可能有多個分頁或裝置同時查看。
- 主要即時通訊是後端通知前端，不需要把操作改成雙向 socket 協定。
- 目前尚無效能量測證明輪詢已構成瓶頸；本方向同時追求較低更新延遲、減少空查詢及更清楚的觀測責任，不先承諾節省比例。
- 玩家清單仍由 Minecraft provider 透過 RCON 定期取得；Generic server 不因此新增玩家查詢能力。

## Scope

- 以單一 SSE 訂閱通道提供 runtime/status、準備進度、logs 新增及已知 Instance 設定變更的通知。
- 保留 HTTP 作為初始快照、重新同步、logs cursor 補抓及 Start／Stop／Prepare／Save／送指令的操作入口。
- 使用者後續確認 logs 採「正常增量、落後太多則全量重新同步」：全量僅為後端目前保留的最近最多10,000行，不讀磁碟完整歷史；快照與cursor一起取得，前端整份替換後繼續增量。
- 將 RCON 觀測節奏集中由後端管理，避免每個瀏覽器各自帶動相同查詢；合併進行中的觀測，並明確處理失敗退避與關閉。
- 將定時讀取區分為即時狀態、低頻重新檢查與按需資料。Java inventory、catalog、設定 editor 仍按需取得，不全部塞進事件流。
- 在觀測結果中區分「沒有玩家」與「資料未知／失效」；既有 RCON 回應解析失敗可能保留舊名單，不得把舊值推播成新鮮資料。

## Non-goals

- 不引入 WebSocket、外部 broker、資料庫、持久事件日誌或通用 event-bus framework。
- 不把所有 GET 改成推播，也不以 SSE 作為指令執行、儲存確認或交易通道。
- 不增加 Players 專頁、玩家管理、歷史線上紀錄或遊戲插件。
- 不改 instance identity、setup／Start 邊界、process ownership 或持久化格式。
- 不藉此重設計 UI、重寫 onboarding／editor state machine 或恢復 paused mission。
- 不自動 commit、push、部署或重啟使用者服務。

## Constraints

- 維持 Go 單一 binary、內嵌靜態 Svelte SPA，基礎執行不依賴額外服務。
- SSE 只負責通知／傳遞觀測結果；HTTP Save 的 confirmed response、revision/CAS 與既有 authority fences 仍是儲存判定依據。
- 推播不能覆蓋未儲存草稿、清掉其他頁面的 dirty guard、回退已知較新 authority，或因重連重送操作。
- 初始快照與開始訂閱之間不能無聲漏掉變更；重連、Rootlet 重啟與 log buffer 超出保留範圍時，必須有明確 resync 路徑。不承諾每個事件恰好送達一次。
- Logs 沿用有界buffer／cursor，少量增量補抓後若仍落後就改取一次保留範圍快照，不持續分頁追趕。快照內容與cursor須原子取得；失敗不先清除同epoch現有畫面，成功後替換並標示重新同步。訂閱者不能阻塞process stdout、準備進度或核心操作。
- RCON 與 provider 特定規則仍留在 provider；core／HTTP 不加入 Minecraft 回應格式特判。
- 外部修改設定檔不一定有內部事件；需保留明確重新讀取或低頻檢查機制，不能假定所有變動都由 UI 產生。
- 訂閱、觀測 loop、取消與 process shutdown 必須有明確 owner；不能每個分頁各建一個後端 RCON loop。
- 上線前需驗證更新延遲、閒置請求量、多訂閱者查詢次數、重連補抓、慢客戶端、玩家資料失效及既有 editor 安全；不能只以 SSE 可連線作為完成證據。

## Chosen Direction

採用混合模式：Rootlet 已知的 process／log／準備進度變化透過 SSE 通知；玩家資料由後端統一輪詢後通知；初始載入、恢復同步與操作使用 HTTP。

理由是主要需求為單向通知，SSE 足以改善即時體驗，又可重用既有 HTTP API、log cursor 與 revision 邊界。不把 transport 更新誤當成資料來源已事件化，也不為此建立大型通訊框架。

事件內直接帶快照或只通知重新讀取、logs 是否直接傳 batch，留待實作規劃依一致性與流量需求決定；避免每行 log 都各觸發一次 GET。

Logs補同步採已確認的簡化方向：正常增量、差距太大或cursor失效即整份換成目前保留範圍，不為追趕建立多輪分頁流程。

## Alternatives Considered

- 只優化輪詢：可做 visibility gating、自適應間隔與後端合併，改動小；但狀態與 logs 仍有固定查詢及等待下一輪的延遲，未作為長期主方向。
- 全面 WebSocket：支援雙向通訊，但目前操作已由 HTTP 清楚承接，沒有足以抵銷協定與重連複雜度的需求。
- 只新增 SSE、不調整後端觀測：無法完整解決讀請求驅動 RCON 的責任問題，也可能只是把空查詢移到另一條路徑。

## Open Questions

規劃時已採下列工程預設，詳細時序及驗證以同名 plan 為準，沒有等待使用者決策的阻擋：

- 三個 domain 的合併 invalidation，不傳設定或 log 本文；HTTP 沿用既有快照／cursor。
- Logs建議每輪最多一批增量（目前每批最多1,000行）；仍有hasMore、cursor reset／過期則改抓一次最多10,000行的保留快照。初次載入／Rootlet換epoch直接取快照；這是記憶體保留範圍，不是整個log檔。
- 每次連線先 resync；SSE 與 live HTTP 都提供同一 server epoch，純 HTTP fallback 亦可辨識重啟。事件 sequence 不等於 log cursor 或設定 revision。
- 後端單一 observer 不依訂閱者啟停，正常2秒觀測、失敗退避上限30秒；preflight 有獨立可取消 waiter 與有界共享 query。
- 隱藏分頁暫停自動讀取／關 stream，恢復可見後補同步；可見頁面保留30秒 Instance/readiness 重新檢查外部變動。
- SSE 失效降級10秒 HTTP 同步，恢復後停止 fallback；heartbeat 不導致快照空查詢。
- 使用既有 Huma SSE helper，明訂 write deadline、10秒整體 shutdown budget 與 HTTP handlers drain 後才關 shared Console。實際 proxy／平台相容性仍需驗證，不新增遠端暴露。

若使用者要求背景分頁持續 live，或完全禁止 fallback polling，才需改變上述使用契約；其他頻率可依實測調整，但不能削弱恢復與草稿安全。

## Next Step

方向與logs全量補同步策略已確認，使用者後續明確要求開始實作。實作／驗證狀態以 `.ramblings/checklists/2026-11-27-live-updates-sse.yaml` 為準；規劃見同名plan，不以brief宣稱完成。不恢復paused mission，也不自動提交或部署。
