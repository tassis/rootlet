# Live Updates via SSE Maintenance Plan

**Goal:** 用 SSE 合併通知、HTTP 快照／增量 logs 與後端共享 RCON 觀測，降低即時更新延遲及固定空查詢，同時保留既有操作與草稿安全。
**Current Risk:** 高。訂閱與快照交錯、Rootlet 重啟後 cursor 重用、延遲 RCON 結果、慢訂閱者及 shutdown 都可能造成漏更新、假狀態或阻塞；規劃時尚無效能基線，後續量測與驗收證據記於 checklist。
**Approach:** 採三個domain的有界invalidation通道，不傳設定authority或log本文；瀏覽器沿用HTTP GET，logs正常增量、落後太多改取目前保留範圍的完整快照。觀測由一個後端owner管理，不依瀏覽器數量增加。先建立通知／觀測與恢復契約，再接SSE和前端，最後以可控時序及真實串流驗證。
**Verification Strategy:** Go 單元／race tests、真實 httptest SSE、fake RCON query counts、Node transport-state tests、隔離 binary 的真實 EventSource browser cases，以及既有 editor／onboarding／import 回歸與 make test。模擬 transport 不當作真實 Minecraft 執行證據。
**Parent Mission:** None；`.ramblings/missions/2026-11-23-rootlet-product-foundation.md` 保持 paused，僅作歷史約束。
**Parent Phase:** N/A；獨立、單一 plan 的跨 stack 維護，不恢復 deferred phase。

---

**Execution State:** `.ramblings/checklists/2026-11-27-live-updates-sse.yaml`
**Planning Input:** `.ramblings/briefs/2026-11-27-live-updates-sse.md`
**Code Baseline:** 規劃時main ref為 `33020ce28307e7995d50096a0bcfe346698f1cd2`；執行時已核對相符，保留三份既有SSE artifacts。規劃時未重跑產品測試；後續實作與實測以checklist為準，每次重入仍須核對HEAD／工作樹。
**Execution Gate:** 使用者在規劃收斂後明確要求開始實作；執行進度／證據以同名checklist為準，下列契約不代表功能已完成。不得自動commit／push／部署。

## 設計決策與邊界

### 1. 傳輸與資料責任

- 新增 `GET /api/v1/events`，採目前已依賴的 Huma v2.41.0 `sse.Register`；不新增套件或手寫另一套 SSE framing。沿用 Chi、requestSafety、loopback／Host 限制，不開放 CORS 或對外監聽。
- 只通知 `runtime`、`logs`、`instance` 三個 domain。初次連線／每次重連先送 `resync`（三者全取），其後送 `invalidated`（合併後的 domain 集合）。不推播原始錯誤、密碼、內部 provider config 或完整設定 payload。
- Start／Stop／Prepare／Save／送指令保持 HTTP；事件不代表操作成功，不授權自動 retry，也不觸發 onboarding／安裝／自動導頁。
- Java inventory、catalog 與 Settings editor 仍按需載入；相關寫入只通知 Instance/readiness／觀測可能改變，不強迫重載其他分頁未儲存的表單。

### 2. 有界通知、訂閱與恢復

- Manager 擁有一個小型具名 updates notifier，不引入通用 event framework。每位訂閱者保留 domain bitset／最新 sequence 及容量 1 的喚醒訊號；訊號滿時只合併，不能遺失先前 domain，也不能阻塞 producer。
- 訊息最多每100ms合併送一次；第一筆resync立即送。訂閱登記先完成，才送第一筆resync；絕不持鎖等待socket write。Bitset／sequence才是資料，channel只是edge-trigger喚醒：一個notifier mutex統一保護subscriber集合及pending，Publish在鎖內OR domains／更新sequence後nonblocking signal，Take在同一鎖內swap-and-clear；initial resync獨立於pending，close/unsubscribe冪等，wake channel不關閉以避免send/close競態。
- Event ID 採每個 Manager 啟動唯一的 opaque epoch＋單調 sequence 字串；獨立於 log cursor、設定 revision。Payload明示`serverEpoch`，客戶端只比對epoch是否相同，不以JavaScript Number解析uint64，也不從事件ID推斷設定新舊。
- 三個live HTTP GET（instance/runtime/logs）一律附`X-Rootlet-Epoch` response header，值與SSE的serverEpoch相同，且必須是產生該快照的Manager epoch。透過instance-local API response callback讀取，不新增全域mutable metadata store；無SSE時也能辨識重啟。錯誤response若有有效header也納入epoch檢查，但不是操作成功確認。
- 不保存 replay history；無論 `Last-Event-ID` 是舊值、同值、未知 epoch 或無效字串，每次連線都 resync，不能因看似追上而跳過快照。服務端不回播舊事件。
- 瀏覽器在收到首筆 resync 後抓 HTTP 快照，此時 listener 已存在。同步途中來的新通知保留 queued bit，完成後再讀一次；HTTP 失敗保留待同步狀態，以退避重試 GET，而非等另一個可能永不發生的事件。
- 相同epoch重連先以現有log cursor補抓一批，仍落後則切快照；從SSE或HTTP發現不同epoch時先遞增read/log generation、清除舊歷史並取得新epoch的完整保留快照。讀request須先通過起始generation／owner檢查，才能接受其epoch；不能讓失效舊response把epoch切回去。觸發epoch切換的舊generation batch不直接append，改排新generation完整同步。即使新process的cursor恰與舊cursor相同，也不能把兩段歷史接起來。
- **Logs同步契約（使用者已確認）：** 初次載入／新epoch直接取保留快照；正常每輪最多一批增量（既有上限1,000行）。若該批`reset=true`或`hasMore=true`，不先把這個partial batch套到畫面，而是改取一次完整保留快照。取消16頁預算／多輪追趕；新事件代表新的待同步工作，不是無限追舊backlog。
- 擴充同一logs GET的`snapshot=true`模式，省略after；snapshot與非零after同時出現回400。預設after模式維持既有1,000行批次／reset／hasMore契約。Snapshot只複製記憶體目前保留的最多10,000行，於logBuffer同一鎖下取得lines與cursor，回既有LogBatch形狀且`reset=true, hasMore=false`；不讀磁碟、不修改buffer/cursor、不觸發logs通知。新mode／epoch header列入OpenAPI。
- Snapshot成功且owner／epoch仍有效才整份替換前端logs與cursor，補一則本地「已重新同步，僅顯示最近紀錄」提示；失敗保留同epoch原畫面／cursor，維持pending並有界重試snapshot，不退回分頁追趕。Snapshot生成後新增的logs由queued invalidation及回傳cursor接續增量，不清掉讀取途中到達的新通知。
- Log buffer reset／restore／expiry仍由既有reset訊號識別，但恢復統一走保留快照；不用event sequence取代log cursor。

### 3. 觀測 owner 與頻率

- 一個 Manager-owned observer，application 明確啟動、取消並等待結束。constructor 不偷偷啟 goroutine，測試與相容入口也需明確 start／cleanup。
- 即使沒有 SSE 訂閱者仍觀測，避免無 UI 時失去外部 RCON runtime 的偵測，或改變 Start／Stop 的必要前置檢查。不改「Rootlet 未持有 PID 就不能 Stop」的所有權規則。
- 建議正常RCON間隔2秒，失敗採2／4／8／16／30秒有界退避；啟動、設定變更與必要action preflight可喚醒／要求新鮮觀測。背景與preflight共用single-flight key，至少含runtime generation、provider kind/identity與Console settings fingerprint；fingerprint含密碼但不對外公開。全域最多一個executing query及一個合併後latest desired key；相同key共用，不同key快速變動只替換pending，不能各啟goroutine堆在client鎖上。
- `FreshObservation(ctx)`即使observer loop未啟動，也能自行執行或加入query，不得只送wake後永遠等loop。實際query使用Manager owner-controlled最長2秒context，waiter可獨立取消但不能取消別人的query；無Console立即完成且保持既有狀態語意。背景排程可沿用2秒節奏，但action preflight必須取得呼叫開始後發起或仍在進行且key相同的query結果，不以已完成cache冒充新鮮觀測。若key失效則在caller期限內重取或明確回錯，不用舊結果准許Start。
- Runtime GET改讀快照，不再同步打RCON；Start／Prepare保留FreshObservation前置語意，直接Manager callers也須走同一操作檢查／共享觀測，不要求事先啟動loop。保持必要的direct-call測試，不能僅修HTTP入口。
- `Runtime()`目前還會選provider／Inspect；改為零store／provider／network I/O的快照。Fallback maxPlayers cache在startup、內部configuration/provider變更及30秒metadata重新檢查時更新，無有效值採既有20預設；失效provider不可保留上一個provider的capacity。2秒RCON loop不呼叫Launch.Inspect，不擴張完整Instance快照cache。
- 準備中不讓 observer 卡在長時間持有的 instance mutation gate；遵守 `instanceMu → mu` 次序，不持 Manager 鎖進行 I/O。Query 前後檢查 runtime／provider／設定 generation，舊結果不得把已停止／重啟／切 provider 的狀態改回 online。
- 外部provider／server.properties變動不靠內部generation猜測：query前後重驗provider/Console observation key，disable RCON或address/password改變時丟棄舊結果、重新排觀測。舊provider連線只在相關操作結束後關閉，不跨provider回填玩家或capacity。
- 完整外部capture／登記序列化，Manager以單調key token記錄最新已知key；Query、metadata與command-roster真正commit時須在mu下同時驗key/token/runtime generation，不只在取得鎖前重驗。外部key改回原值（ABA）也不能重新授權舊結果；token不對外、不與設定revision混用。
- RCON query、操作指令、Stop與Close維持單一client序列化；需補可取消的等待與涵蓋多packet讀取的總deadline，不能只在取得mutex後檢查context。背景取消不得關掉仍被操作使用的連線；waiter取消與實際query owner取消分開。服務關閉先停observer/streams、HTTP handlers drain後才關shared Console，不改遊戲process停止政策。
- `LastCheck` 可更新但不單獨觸發 runtime invalidation；只在顯示狀態、玩家／數字、連線／錯誤、準備進度等語意改變時通知，避免把 2 秒輪詢原封不動包成 SSE。

### 4. 玩家有效性、背景與降級

- 新增 public `rcon.playersKnown` boolean，連線成功不等於玩家資料可解析。合法空清單是 known=true／0人；Query 失敗、未啟用或無法解析時 known=false，清舊名單，UI 顯示未知／無法取得，不顯示「0人」或舊名單冒充新資料。
- Provider 仍負責解析；以 `ConsoleObservation.Players == nil` 表達未知、非 nil 空陣列表達已知無人，於 contracts 註解／測試固定。不把 Minecraft regex 搬到 core。
- 可見頁面只有一條 EventSource，跨 route 保留。隱藏時關閉訂閱並停止自動 GET／fallback／instance timer；恢復可見後重新連線 resync。操作已送出仍按原流程接收 confirmation，不因隱藏視為取消。
- 保留可見頁面每 30 秒 Instance/readiness 重新檢查，及明確 Refresh／focus resync，覆蓋外部檔案修改。不引入 filesystem watcher 或完整 readiness cache。
- SSE 每 15 秒送無 event ID 的 `heartbeat` event；不觸發 GET。45 秒未收到任何 stream 訊息視為 stale，關掉舊 source、以有界延遲重連。Server 每次 send 使用 Huma 的有界 write deadline，失敗即取消訂閱。
- 首次連線 5 秒尚未收到 resync，或既有連線 onerror／stale，進入低頻 HTTP fallback：立即排一次同步，之後每 10 秒同步三個 domain；EventSource 原生重連繼續。收到有效 resync 後先停 fallback、再排完整同步，不能同時維持兩套常態輪詢。
- 缺少 EventSource 時直接 fallback；GET 同步失敗使用有界延遲，與 fallback／事件合併為同一批待同步工作。僅重試讀取，不重送操作。UI 提供簡短 degraded／reconnecting 狀態，保留可操作 HTTP，不因 SSE 壞掉鎖整個介面。

以上皆為技術預設，沒有需使用者先決定的阻擋。若要求背景分頁持續 live，或要求 SSE 不可用時完全不輪詢，則需在實作前調整此契約。高風險部分是同步與觀測生命週期，建議獨立設計審查，不以引入更大型框架解決。

## Task 1：建立執行基線與證據入口

**Why / Risk:** 中；先量實際查詢與時序，不能把無量測的效能假設當成果。
**Files:** Read `internal/{app/app.go,cli/root.go,httpapi/router.go,httpapi/lifecycle.go,lifecycle/manager.go,lifecycle/console.go,rcon/client.go}`、`web/src/routes/+layout.svelte`、`web/test/{instance-editor-browser,import-browser,onboarding-browser}.test.js`、`Makefile`、`AGENTS.md`；Update 本 checklist。

**Steps / Verification:**
1. `git status --short`、`git rev-parse HEAD` 核對新基線；不 reset 既有 artifacts。列 mutation／Refresh callers，確認 compatibility/test constructors。
2. 從 `web/` 跑 `npm test`、`npm run check`、`npm run build`；根目錄跑 `go test ./...`。記錄 opt-in skips，不算 DOM 證據。
3. 以 fake Console 的 call counter／可控 query gate 與隔離 root 建立成本基線；browser 記錄 20 秒閒置請求數、單次狀態／log 更新延遲。只在測試內加觀測，不加 public debug endpoint。
4. Svelte 分析／修改先載入相關 skills，MCP list-sections 後讀 lifecycle、state、derived、stores、navigation 文件。高風險時序使用 gate／假時鐘，不靠任意 sleep 讓測試碰巧通過。

**Completion / Re-entry:** 有 HEAD／工作樹、實測基線、所有 producer／consumer 的檔案清單；baseline 失敗先分類。重入先確認 source 與證據是否仍對應。

## Task 2：有界 notifier 與 log／progress mutation 通知

**Why / Risk:** 高；漏 producer、通知清除競態、通知在鎖內阻塞會讓 stream 不可靠。
**Files:** Create `internal/lifecycle/updates.go`、`internal/lifecycle/updates_test.go`；Modify `internal/lifecycle/{manager.go,preparation_progress.go}`；Verify/extend `internal/lifecycle/log_test.go`（含原子保留快照）。

**Steps:**
1. 建立固定三-domain notifier、epoch/sequence、Subscribe／unsubscribe／close，原子登記並保留 initial resync。Bounded pending bitset 與喚醒，不做 event history。
2. Log Write／Append／reset／restore 與所有 preparation mutation 在解鎖後發通知；partial line 不產生可讀內容時不虛發 logs。進度值未改變不通知。
3. 覆蓋 begin/finish preparation、Start、Stop request／rollback、wait exit、preparationError/history 等狀態轉換；設定／identity/readiness 變化通知 instance，而非每個 progress tick 都重做昂貴 Instance GET。
4. 新增logBuffer／Manager的唯讀snapshot操作，於同一鎖下複製目前保留lines與cursor，固定reset=true／hasMore=false；不自行分頁、不讀磁碟。維持10,000行上限，讀快照不得造成invalidation迴圈。

**Execution clarification:** 準備期間仍持有instanceMu mutation gate，progress可在此期間排固定記憶體通知；notifier絕不callback／I/O或反向取得Manager locks，且所有hooks都在mu／logBuffer.mu解鎖後。已重現restore回退cursor會重用暫時reset的可見cursor、令After錯誤回空且reset=false；restore改分配新的cursor範圍強制舊客戶端重新同步，保留內容／增量分頁API形狀不變。

**Verification:** `go test ./internal/lifecycle -run 'Test(Update|Log|Preparation)' -count=1`；測domain合併、滿訊號、publish與take交錯、取消／close併發、reset/restore、慢／不讀subscriber不影響producer。測snapshot的空／滿／超保留範圍、並行append／reset／restore時lines與cursor一致、取完快照後After(cursor)只回新增內容，唯讀snapshot不改cursor也不發通知。相關測試接入`-race`。
**Completion / Re-entry:** 每個 producer 有對應測試，所有 notify 在解鎖後、記憶體有界；既有 log cursor 契約不變。先檢查 notifier 和 hooks 再補缺，不重複加通知路徑。

## Task 3：共享 observer、runtime 純讀與玩家有效性

**Why / Risk:** 高；背景 Query 與 Start／Stop／切 provider 競態可能回填錯誤 runtime，或變更既有 ownership。
**Files:** Create `internal/lifecycle/observer.go`、`internal/lifecycle/observer_test.go`；Modify `internal/lifecycle/{manager.go,console.go,instance.go}`、`internal/provider/contracts.go`、`internal/httpapi/lifecycle.go`、`internal/rcon/client.go`；Verify/extend `internal/rcon/client_test.go`、`internal/provider/minecraft/console_test.go`、`internal/integration/minecraft_console_test.go`。

**Steps:**
1. 建立明確Start／cancel／wait owner、single-flight background／preflight與有界退避；測試可注入時鐘／Console，constructor不啟動。FreshObservation不依賴loop，query獨立2秒context，waiter取消互不影響；補client等待與多packet總deadline。
2. 移除runtime GET的同步外部觀測；保留HTTP與direct Manager action preflight的新鮮查詢及無owned process的外部RCON偵測。Cache fallback metadata，在startup／change／30秒tick更新；Runtime()不得讀store／provider，並測Inspect/query call count為零。
3. Commit Query結果前檢查runtime generation及重驗provider／Console settings key；Start、Stop、wait、config change與外部RCON disable／換address/password都使不適用結果失效。指令回覆中的玩家更新也套相同有效性及通知規則，不只保護background Query。
4. 新增 playersKnown，nil／空陣列有效性固定；成功／失敗語意 diff 排除 LastCheck，避免同名單每2秒送事件。Unknown 只清玩家觀測，不把 RCON 解析 warning 當 process 死亡。

**Verification:** `go test ./internal/lifecycle ./internal/provider/minecraft ./internal/integration ./internal/rcon -run 'Test(Observer|Runtime|PlayerList|RCON|Update|Client)' -count=1`。測多GET／多訂閱仍一query、無訂閱／loop未啟動的preflight、waiter取消不取消其他人、無Console立即完成、失敗退避／恢復、同名單不通知、合法0人／解析失敗、query held→Stop/exit/restart/provider或外部settings變更→release舊結果被拒絕；rapid key churn仍至多一executing＋一latest pending，operation preflight不讀過期結果。保持RCON-only Stop拒絕與generic ownership tests；client驗等待取消、multi-packet總deadline及active command不被observer close干擾。
**Completion / Re-entry:** runtime GET 不依網路／昂貴 Inspect，背景 loop 不繞過安全檢查、可取消等待；列出 compatibility callers 的更新。已存在 observer 先核對只啟一份。

**Execution clarifications:**
- 已完成但仍屬本次呼叫開始後發起的相同key/token query，可供等待舊key的既有waiters共用；使用有界ticket／一份last result，不建立歷史或每key工作佇列。新呼叫不能取用呼叫前就完成的觀測。
- FreshObservation的有效失敗與stale／cancel區分：RCON不可用但新鮮失敗已寫入快照時，Start仍依原offline／ownership規則判斷，不能要求尚未啟動的伺服器先有RCON；stale／取消則不以舊cache准許操作。
- Console是Manager共用服務，不在單次process exit時Close，以免舊wait清理關掉新啟動的服務；Task5須在observer取消且HTTP handlers drain後關閉application所擁有的Console。
- Minecraft／Source RCON沒有可假定通用的回覆終止sentinel。本輪保留authenticated connection reuse與有界idle判斷；每個packet一致驗ID/type，只忽略已發出過的正數較舊response ID，future／negative／wrong-type一律回錯並關連線。總deadline涵蓋等鎖／認證／所有packet，不能以新packet延長；不宣稱idle heuristic提供完整回覆的協定級保證。
- 原`Refresh`保留為明確FreshObservation相容入口，不再提供舊1.5秒time gate；HTTP GET完全不呼叫它。既有直接呼叫fixtures保留constructor-only，production periodic observer啟動與Console最終關閉仍由Task5接入。

## Task 4：持久化／設定操作的 invalidation 邊界

**Why / Risk:** 中高；只在最後 HTTP 200 才通知，可能漏掉「已存成功但後續 projection 失敗」；讀取時通知又可能形成迴圈。
**Files:** Modify `internal/lifecycle/{configuration.go,manager.go,updates.go}`、`internal/httpapi/{errors.go,settings.go,java_routes.go,provider.go,provider_settings.go,router.go}`、`internal/settings/settings.go`、`internal/provider/contracts.go`；Verify `internal/httpapi/instance.go`，Manager mutation不由handler重複通知；Read `internal/lifecycle/{preparation.go,hook.go}`。Create `internal/{app/live_updates_test.go,httpapi/mutation_test.go,lifecycle/configuration_updates_test.go,integration/live_updates_test.go}`，Extend `internal/settings/settings_test.go`、`internal/lifecycle/observer_test.go`。

**Steps:**
1. Bootstrap／UpdateConfiguration在commit後、snapshot／HTTP projection前保證Instance invalidation，覆蓋draft共用路徑；Runtime只有快照欄位真的變化才通知。Export在manifest寫入後、follow-up preview前通知。準備內部的identity／artifact／completion／reservation／rollback都在instanceMu交易gate內，使用operation exit既有Instance invalidation、於gate釋放前發布；不替每個provider進度或store建立callback，讀者只能在gate釋放後取得完整結果。
2. 透過 handler dependency 注入窄的 invalidation／observer wake 操作，保留 dependency-only handler structs。Rootlet managed-directory、Java install、provider settings/actions 變更後通知 Instance/readiness 並喚醒相關觀測。
3. Provider helper 可能部分寫入後回錯時可保守 invalidation，但不可宣稱成功；失敗的 CAS／validation 不偽發成功訊息。純 preview／GET 不每次發通知。
4. 不替 Settings／Java library 新增跨分頁 auto-reset；原本 revision-conflict／manual reload 與 local draft 保留。

**Execution clarifications:**
- Manager.InvalidateInstance只提升observation generation、排Instance通知並wake observer，不直接假造Runtime變更或宣稱操作成功。Handler以窄func()依賴接入，resource邏輯仍在原檔。
- Local configuration失敗後只在mutation attempt路徑對照實際before／read-after State，而非拿stale client revision當before；偵測到已寫入或結果不可確認時重新同步，已知無改變的CAS／validation失敗不通知。成功update/bootstrap仍在後續projection前通知。
- Provider invalid／conflict分類須代表確定未commit；其他helper錯誤可能發生於write／activation後，保守invalidation但原HTTP錯誤不變。不增加新error hierarchy。
- Rootlet settings的post-write路徑檢查也可能回ValidationError，不能只看error類型。Store.Update在已replace但投影失敗時保留既有Document.Revision作commit provenance（其他欄位無效）；handler見新revision即通知，仍回原錯誤且不回partial成功資料。私有Load/Update依賴與committedDocument helper提供決定性測試，不加production debug hooks、修改儲存格式或刪驗證。
- Sync／post-write投影故障以真實持久化＋私有邊界seam、HTTP projection gate驗證，沒有聲稱注入真實filesystem sync fault。實際provider route測試只寫owned dummy EULA／properties；Java install用fake service，沒有真實遊戲或Java執行。

**Verification:** `go test ./internal/app ./internal/httpapi ./internal/integration -count=1`。測成功變更、已存但projection error、CAS409、provider設定／EULA/RCON action、Java fixture install／目錄更新的domain；以gate證明commit後、projection／response前已publish。連續GET不造成事件→GET→事件迴圈。此步不宣稱dirty editor DOM已驗，PUT自身SSE早於ACK的草稿安全留Task7/8；真實安裝亦非此前提。
**Completion / Re-entry:** 每個會影響 live/readiness 的寫入有通知或明確低頻重新檢查 fallback；沒有改格式、revision、私有 identity 或 adoption 授權。先查共用 mutation hook，避免 handler 再發重複通知。

## Task 5：SSE endpoint、heartbeat 與 application shutdown

**Why / Risk:** 高；header 已 flush 不代表 subscriber 已登記，HTTP Shutdown 也不會自動結束一直開著的 SSE。
**Files:** Create `internal/httpapi/events.go`、`internal/httpapi/events_test.go`、`internal/app/shutdown_test.go`、`internal/cli/server_test.go`；Modify `internal/httpapi/{router.go,lifecycle.go,instance.go}`、`internal/lifecycle/updates.go`、`internal/app/app.go`、`internal/cli/root.go`；Verify `internal/httpapi/instance_openapi.go`，epoch headers／snapshot query直接由typed輸出／輸入及SSE operation描述產生；Read `go.mod`、Huma v2.41.0 SSE文件／source參考。

**Steps:**
1. `sse.Register`在SPA wildcard前登記，指定text/event-stream／事件schema；設no-cache、代理不緩衝header。不額外添加HTTP/2不適用的Connection header。Middleware或typed headers替三個live GET附固定Manager epoch，OpenAPI同步記錄該header，不改既有JSON body供一般caller使用。
   Logs handler新增snapshot query並呼叫Task2原子快照；固定10,000行保留範圍，非法snapshot／非零after組合回400。預設增量endpoint行為不改，快照仍附同一Manager epoch。
2. 先 Subscribe 再送 resync；100ms 合併 invalidations、15秒 heartbeat、選 request context／shared close；每次 send 錯誤立即退出並 unsubscribe。核對 Huma 5秒 per-write deadline 及 middleware Unwrap/Flusher 能力，不修改全域 timeout 來掩蓋問題。
3. Application 暴露明確的 live-updates start／close，listen 成功後、Serve 前啟動；close 只管理觀測與 streams，不偷偷 Stop 遊戲。啟動失敗／Serve error／signal 各出口都 cleanup。
4. Shutdown使用總10秒budget：先cancel observer／關notifier令SSE退出，再用剩餘期限HTTP Shutdown以drain actions，handlers結束後才Close shared Console；5秒per-write deadline必須小於整體budget。超時則server.Close強制取消連線，有限等待owner結束並回報shutdown error，不謊稱graceful。Serve error走相同cleanup；測試fixtures明確註冊cleanup。

**Verification:** `go test ./internal/httpapi ./internal/app ./internal/cli -count=1`。真實`httptest.NewServer`讀stream，驗resync前後mutation、unknown Last-Event-ID、heartbeat不變ID、三個live headers／SSE epoch一致、API404／SPA、disconnect、慢writer deadline與兩subscriber隔離。分別測idle stream、blocked send、active command、Serve error的shutdown；正常cleanup在10秒budget內，forced-close路徑明確回錯且不先close active shared Console。用gate／注入ticker，ResponseRecorder不算socket背壓證據。
**Completion / Re-entry:** 預設server保留ReadHeaderTimeout，不新增全域WriteTimeout；所有出口無owned observer／subscriber leak，OpenAPI只有預期events path／epoch headers／playersKnown／logs snapshot query。以Go HTTP tests驗snapshot一次回完整保留範圍與cursor、reset=true／hasMore=false、after模式仍每批上限1,000、非法組合400；先查live-updates owner已否接入再續寫。

**Execution clarifications:**
- Huma2.41以Go type對應event名，resync／invalidated必須是不同defined types；heartbeat也是獨立model。使用Sender的IDString／Retry，不手寫SSE framing；每個handler只有一個sender goroutine。
- Pinned helper在呼叫訂閱函式前已flush headers，且每次send的5秒deadline未清除、Flush錯誤不直接回傳。SSE-only ResponseWriter用ResponseController委派flush、送後清deadline並以failure channel結束訂閱，避免HTTP/2 idle reset或錯誤後殘留；不支援bounded streaming writes的transport於訂閱前回503，不修改Huma全域timeout。
- App保持constructor-idle，StartLiveUpdates只在listen成功後呼叫。StopLiveUpdates先封住新request admission、關notifier並取消／等待observer；Close再等所有已接收handler退出後才關共用Console一次，timeout可重試，不停止game process。
- CLI以command.Context作signal parent便於無OS signal測試。總budget10秒，前80%留給graceful HTTP Shutdown，逾時server.Close後以剩餘時間等取消／drain；回傳原始錯誤，不謊稱graceful。listen／Start／Serve各失敗出口同樣關閉app資源。
- 串流證據分為HTTP/1與HTTP/2 idle超過5秒後再寫、wire-level heartbeat無id欄位（不是空id值）、原生TCP小buffer／deadline-clamp背壓、可見flush-error wrapper、Close時的active handler及forced HTTP action取消。Native EventSource與畫面同步仍屬Task6–8。

## Task 6：前端 transport helper 與可重入同步排程

**Why / Risk:** 高；單純刪 timer 會讓 logs 事件在 in-flight 時被丟棄，或 GET 失敗後永遠不再同步。
**Files:** Create `web/src/lib/live-updates.js`、`web/test/{live-updates.test.js,api-client.test.js}`；Modify `web/src/lib/api/{client.ts,rootlet.ts}`；Read `web/src/lib/instance-refresh.js`。Helper專用於本通道，不新增全域store、通用scheduler或框架。

**Steps:**
1. helper 以 instance-local callbacks／EventSource factory／timer dependencies 管理同源 URL、resync／invalidated／heartbeat parsing、epoch、visibility、fallback與dispose；不擁有 configuration／runtime store。
2. 將events URL與API routes靠近管理；domain白名單／有限payload，無效事件以有界resync恢復。apiRequest加可選instance-local response metadata callback，僅live GET傳入；保留既有body回傳與其他callers。先驗read owner/generation，再讀HTTP X-Rootlet-Epoch／SSE serverEpoch；fallback與初次快照都能辨識重啟，不由舊response切回舊epoch。
   Logs API增加同endpoint的snapshot讀取函式，沿用LogBatch／metadata callback，不以`after=0`的普通分頁假裝全量快照。
3. 合併 event domain、首筆快照、fallback及focus work。Pending在開始讀時取走；讀途中新 event 仍留下下一輪。失敗保留 domain並有界重試；成功前不標成已同步。
4. 規定首次5秒、fallback10秒、heartbeat15秒／stale45秒、重連上限30秒；EventSource onerror 用原生重連，不每次 error 再建第二條。只有 stale watchdog 明確 close 舊 source 後才重建，fallback同時仍最多一份。

**Verification:** 從`web/`跑`node --test test/live-updates.test.js`；fake EventSource／timer驗handshake、event during GET、失敗無後續event仍補讀、epoch改變／同epoch重連、error→fallback→resync、無EventSource、hidden／visible／dispose、focus/pageshow、malformed event。特別測只有HTTP且新舊cursor相同的restart、先回新epoch後回舊GET、metadata error response與失效owner；最多一source／一retry，無POST/PUT重送。
**Completion / Re-entry:** 同步待辦不因in-flight或失敗消失，close後所有callbacks/timers無作用；helper可由Node tests獨立驗證，沒有拉入Svelte狀態。

**Execution clarifications:**
- 三個domain各有pending／running／有界retry，不能用整批Promise.all讓昂貴Instance讀取阻塞logs/runtime。Callbacks只在接受並套用讀取後resolve；失敗reject，obsolete錯誤由呼叫者傳入typed predicate識別而不作普通error/backoff。
- captureRead回傳isCurrent、metadataObserver(Response)及generation-owned AbortSignal。隱藏／dispose／任何首次或後續epoch建立都使舊scope失效並abort讀取；metadata必須先驗scope，再讀header。首次發現epoch也拒絕該批body並重讀，不能讓同時發出的舊initial GET把epoch改回去；null→epoch的hook仍可區分初始載入與歷史替換。
- APIRequest保留前三參數與body/error語意，以可選第四options接metadataObserver/signal；只有live GET wrappers與新snapshot wrapper接入。Metadata在HTTP錯誤與body解析前執行，拒絕或throw皆取消未使用body。成功live response缺少有效epoch當普通read failure退避；沒有header的HTTP錯誤仍保留原status/detail處理。寫入不繼承signal或retry。
- HTTP發現epoch（含初次fallback discovery）會淘汰尚未確認的舊source，避免舊SSE反向覆蓋；同source已ready後不得靠矛盾resync/heartbeat換epoch。Native error保留同EventSource自行重連，只有stale／protocol recovery／constructor failure才以1–30秒有界延遲重建。
- 固定數量timer slots以token拒絕已clear但已排入event queue的舊callback；stale timer也驗source token。純clearTimeout不足以保證舊retry／fallback／stale task不動到replacement ownership。
- API tests以既有TypeScript compiler在記憶體轉譯authored modules，並明確替換／驗證test-only module URL；plain node --test不依賴Node22各小版本的native TS stripping，不新增runner、dependency或生成檔。Task7仍須在body decode後／每次UI mutation前重驗scope，不能只靠API層的header檢查。

## Task 7：接入 layout、純讀 generation 與 roster UI

**Why / Risk:** 高；新事件不能重演剛修好的 stale save／dirty race，Rootlet 重啟更不能套回舊GET。
**Files:** Modify `web/src/routes/+layout.svelte`、`web/src/lib/rootlet.ts`、`web/src/lib/components/{InstanceConfiguration,InstanceOnboarding}.svelte`、`web/src/lib/onboarding-draft.js`、`web/src/lib/api/rootlet.ts`；Read `web/src/routes/instance/+page.svelte`；Extend `web/test/{instance-editor-browser,onboarding-draft,api-client}.test.js`，必要時只調整 `web/test/{import-browser,onboarding-browser}.test.js` 的明確transport fixtures。補強 write provenance 的 header 由 `internal/httpapi/{events,instance}.go` 提供、`events_test.go` 驗 OpenAPI；不改 body／revision 格式。

**Steps:**
1. onMount掛一個helper，將domain送入既有refresh functions；移除正常2秒timer、保留可見30秒Instance check、manual/action refresh。focus與pageshow合併，dispose／hidden停止自動工作。
2. logs改成可queue而不是`logsInFlight`直接return，移除maxLogSyncPages／分頁追趕loop。初次／換epoch直接snapshot；正常先一批incremental，遇reset／hasMore就取一次snapshot，成功才原子替換logs／cursor並提示。Snapshot失敗保留同epoch原內容與cursor、有界重試snapshot；讀取途中event仍queued，成功後再從新cursor做下一輪，不能把partial batch與snapshot重複拼接。
3. GET開始捕捉source/process generation；先檢查owner再接受HTTP response epoch；epoch換代／dispose後晚回覆不得套用，包括runtime、instance error/finally與logs。instance仍保留authorityEpoch、preserveManifestInspection；stream通知不呼叫confirmInitialization或強迫configurationVersion/rekey。HTTP-only fallback與SSE遵守相同規則。
4. Rootlet重啟清舊log歷史、拒絕舊batch；同process重連保留cursor補抓。Save／start/stop已送出的write不被transport generation取消，仍由原confirmed response／ownership guard處理，不盲目retry。
5. RCONStatus初始playersKnown=false；roster把「連線正常但玩家未知」與已知無人分開，簡短顯示live transport降級狀態，不改正常layout／功能入口。

**Verification:** `npm test`、`npm run check`、`npm run build`，每個changed Svelte跑MCP autofixer直到無issues/suggestions。Logs cases驗每輪最多一incremental＋一snapshot、snapshot失敗保留畫面、讀途中新增logs接新cursor、不重複拼接及舊generation快照被拒絕。既有editor cases在真SSE事件與延遲GET/PUT交錯時仍保留新草稿／正常close，包含自己的PUT觸發SSE早於ACK；snapshot refresh不reset未儲存Settings。合法空名單／未知狀態分開驗DOM；不能為新transport改弱原discard／revision assertions。
**Completion / Re-entry:** 正常stream不再2秒GET，logs無無限追趕或stale快照回填；大差距直接換保留範圍，失敗與後續增量有證據。原editor資料安全有新證據；先核對timer／helper是否已接過，避免重複訂閱。

**Execution clarifications:**
- Live domain callbacks 必須 reject 讀取失敗、於 metadata／decode／每次 UI 套用前驗 scope；manual/action refresh 則由外層處理錯誤。既有 coalescer 在失敗與完成交接時仍須消耗 queued work，不可等待另一筆通知才恢復。讀取錯誤按 domain 保留，不能由 unrelated success 清掉操作錯誤。
- 已送 write 不使用 live AbortSignal／不重試，但其成功 ACK 仍可能來自舊 process。API responses 附 Manager epoch；configuration/bootstrap/draft typed success headers 同步列入 OpenAPI。三個寫入 wrapper 只擷取 response-only `writeSourceEpoch` 作確認來源，不更新 live epoch。普通 editor 於 pre/response/current epoch 相符且 canonical refresh 後才推進 baseline／關閉；不相符保留草稿並要求重新核對。
- Onboarding authority recovery 的 configuration/readiness GET 也使用 scope。成功 ACK 的 revision 不得蓋過已觀察的新 authority；initialized session 只有同一 confirmation object 可進入 uncertain 重新驗證，保留 draft/touched 且禁止重送。已知不符才回 editing、提供 explicit reload；未知仍 frozen。這是審查發現的窄修正，不取消一般 initialized freeze，也不把 SSE 當成功確認。
- Legacy browser fixtures 保留真 HTTP epoch headers，競態以明確 gate 取代「恰好第幾次 GET」假設。Onboarding runner 增加隔離 binary 模式自建兩個未初始化 roots 並 cleanup；不使用既有服務、不放寬原 discard／revision／raw argv assertions。

## Task 8：跨 stack證據、資源清理與獨立審查

**Why / Risk:** 高；單元通過不代表真串流、重啟或閒置成本達標。
**Files:** Create `web/test/live-updates-browser.test.js`；Extend `internal/integration/live_updates_test.go`、既有 `web/test/{instance-editor-browser,import-browser,onboarding-browser}.test.js`；Update 本 checklist；Read `web/embed.go`、`Makefile`。

**Steps / Observable acceptance:**
1. 新browser runner沿用owned mkdtemp root／dynamic loopback port／公開bootstrap模式；使用真實EventSource，不mock成計時器。真generic fixture stdout→log與exit→runtime通知、HTTP Start/Stop仍正確；fake RCON另在Go整合證明玩家資料與共享query次數。
2. 控制subscribe前／handshake後／GET途中各發變更，最終保留快照一定追上。Logs超過單批、buffer expiry、reset／restore均在一批增量後切一次snapshot（初次／換epoch直接snapshot）；驗最多10,000行、不讀完整磁碟歷史、整份替換提示、失敗後無新event仍重試快照、快照取得後新logs從對應cursor追加而非重複。取消16頁／持續分頁追趕的驗收目標。
3. Browser驗真斷線重連、同root重啟binary但新epoch／相同數字cursor、延遲舊GET、SSE路徑故障→純HTTP期間restart→fallback→恢復、hidden→visible及兩client。慢subscriber/backpressure／shutdown以Task5 Go真socket測試為主，不把browser runner擴成故障代理框架。
4. 建立20秒idle測量：generic無變更且healthy stream時，首次resync後沒有週期runtime/logs GET；30秒Instance check另計。固定名單fake RCON只按shared observer節奏查詢，訂閱數由1增至2不倍增；LastCheck／heartbeat不導致GET。
5. 通知至DOM在無刻意delay的本機fixture情境目標1秒內；使用事件gate與deadline量測，而非只看畫面最終有更新。若CI抖動無法穩定達標，記實測分佈與原因，不以舊2秒timer作fallback掩蓋。
6. 在開啟的dirty editor中做外部revision／delayed successful save／reconnect，確認草稿、authority與discard guard；重跑既有完整15個opt-in browser cases，新增cases分開記數，不把default skips算pass。
7. 獨立審查聚焦subscribe race、notify lock ordering、stale RCON/GET、write confirmation、shutdown與慢客戶端；有actionable缺陷則補case與修正後再驗。審查是soft risk hint，不取代實測。

**Exact commands:**
```sh
# project root: final cross-stack and race evidence
make test
go vet ./...
go test -race ./internal/lifecycle ./internal/httpapi ./internal/app ./internal/cli ./internal/integration ./internal/rcon ./internal/settings ./internal/serverconfig ./internal/store/serverstate -count=1 -timeout=90s
git diff --check
mkdir -p /tmp/opencode
go build -o /tmp/opencode/rootlet-live-updates ./cmd/rootlet
```
```sh
# web/: run only after latest static SPA build and Go rebuild above
ROOTLET_LIVE_BINARY=/tmp/opencode/rootlet-live-updates ROOTLET_BROWSER_ARGS=--no-sandbox node --test test/live-updates-browser.test.js
ROOTLET_EDITOR_BINARY=/tmp/opencode/rootlet-live-updates ROOTLET_BROWSER_ARGS=--no-sandbox node --test test/instance-editor-browser.test.js
ROOTLET_IMPORT_BINARY=/tmp/opencode/rootlet-live-updates ROOTLET_BROWSER_ARGS=--no-sandbox node --test test/import-browser.test.js
# Runner creates two separately owned, new roots with dynamic loopback ports.
ROOTLET_ONBOARDING_BINARY=/tmp/opencode/rootlet-live-updates ROOTLET_BROWSER_ARGS=--no-sandbox node --test test/onboarding-browser.test.js
```

若不用 binary runner 而選既有 URL 模式，`ROOTLET_ONBOARDING_URL`／`ROOTLET_MANAGED_URL` 必須 export 為兩個 owned 未初始化 root 的新 binary URL；不使用使用者既有 service。啟 browser 先讀 agent-browser skill／core help，不共用其他 session。清理前以 API 確認 owned game process 已 offline 且無 PID，再關 browser／SSE／Rootlet 並等待 exit；只清本輪 owned 資源。

**Completion / Re-entry:** 所有上述證據、未驗平台／proxy限制、實際測試數與清理結果寫回checklist；沒有真Minecraft／Java／Windows執行就不聲稱已驗。跨stack tests通過且無blocking review findings才completed，不自動提交或部署。

## 無 automation 時的明確 fallback

- Go真socket測試仍必須驗headers／flush／disconnect；只用ResponseRecorder不足以結案stream/backpressure。`-race`若環境缺CGO/toolchain，記實際錯誤與恢復條件，不能宣稱race clean。
- 若agent-browser／Chromium不可用，可在owned binary/root以瀏覽器DevTools驗EventSource事件與Network請求：記idle20秒、真stdout／exit、切背景再回來、斷stream／重啟、補log cursor、dirty表單／延遲ACK；保留操作與觀察記錄。沒有可用瀏覽器或無法重現決定性時序，Task8保持blocked，不能以npm unit或舊session取代。
- 未驗實際反向代理時，只宣稱loopback直連成立；buffering headers／heartbeat測試不代表所有proxy相容。計畫不新增遠端暴露或auth，若使用者要求代理部署支援另討論。

## Resume

從同名checklist第一個pending且dependencies已完成的task接續。先讀brief、本plan的固定契約、實際source與HEAD差異，再看evidence；文件存在與規劃審查通過均不代表實作完成。若必須改變已選方向／產品行為，先更新brief決策並取得需要的使用者確認，再同步plan/checklist。
