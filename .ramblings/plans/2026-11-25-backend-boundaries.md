# Backend Boundaries Maintenance Plan

**Goal:** 將後端整理為 lifecycle.Manager 組合 provider 與 runtime 的架構，同時合併重複資料轉換、消除無意義轉呼叫，保留既有使用行為。
**Current Risk:** 高。現有 Manager 同時負責設定、Java、安裝、程序、RCON 與快照；instanceconfig.Service 直接使用 Store 私有鎖。單純搬檔會造成依賴循環，草率合併則可能破壞 revision、驗證後執行及程序所有權。
**Approach:** 已完成 HTTP 與 app 分離，後續先做純改名與 runtime 注入，再穩定儲存交易和受控程序執行邊界，最後抽出 Minecraft provider 與 lifecycle.Manager。每一步保持可建置，行為搬移和邏輯精簡分開驗證。不建立外掛 registry、通用工作流或全域狀態容器。
**Verification Strategy:** 固定現有 API、JSON／TOML、argv、revision、準備重試、取消和程序樹清理測試；增加替身組合測試與依賴方向檢查，最後執行 race、make test 與單一執行檔建置。目標平台無實機驗證時明確註記，不以交叉編譯替代。

---

**Execution State:** `.ramblings/checklists/2026-11-25-backend-boundaries.yaml`

## Context 與範圍

- 本計畫為原 backend-boundaries 計畫的修訂，不另外建立相互競爭的執行清單。Tasks 1–3 的完成證據留在 checklist。
- Rootlet Product Foundation mission 目前 paused，原 Instance Declaration Cutover Tasks 13–14 仍 deferred。本工作是後端維護，不恢復 mission 或宣稱原安全／實機驗證已結案。
- 使用者已確認：onboarding 現有完成後流程與跳轉足夠，保持現況。不新增 Done 畫面、不取消現有 EULA／RCON／preparation 引導、不移動前端流程。
- 不改 `/api/v1` 23 個操作、狀態碼、回應欄位、OpenAPI discriminators、`instance.toml`、`.rootlet/instance.json` v2、Java 選擇語意與內嵌 SPA。
- 不新增非同步工作 API、Stop 取消 Prepare 的新語意、跨程序鎖或重啟後程序接管。現有 request cancellation、停止策略和記憶體所有權原樣保留。
- 不做 commit、push 或其他 publication。每個切片獨立驗證及記錄即可。

## 目標結構

```text
internal/
  app/                       # 建立具體依賴，組裝應用
  cli/                       # flags、listen、HTTP server
  httpapi/                   # 路由、DTO、公開錯誤、OpenAPI、SPA
  server/                    # 原 instance：共用定義、local state、launch 資料
  packfile/                  # 原 manifest：可攜 TOML 解析與輸出
  serverconfig/              # 原 instanceconfig.Service：採用、更新、匯出與條件提交
  store/
    serverstate/             # 本機權威文件、revision、原子寫入及交易
  lifecycle/                 # Manager：操作互斥、Prepare/Start/Stop、快照與活躍程序
  process/                   # OS 程序樹、verified staging、執行與清理
  provider/
    minecraft/               # 遊戲規則、EULA、版本、properties、RCON 語意
      managed/               # Mojang/Fabric/Forge/NeoForge
  runtime/
    java/                    # 原 java：盤點、選擇、安裝、Java 啟動組合
  rcon/                      # 協定 client
  settings/                  # Rootlet 自身偏好，維持現有儲存
```

`process` 是實際承擔平台執行政策的模組，不是轉呼叫 wrapper。`runtime/`、`provider/`、`store/` 起初只是分類目錄，不為了對稱新增空的 root package。log buffer 暫留 lifecycle；只有存在獨立共用需求才另拆 store，不建立第二份可寫 runtime 狀態。

### 檔案按職責合併

本計畫後文列出的新檔名是定位責任的建議，非必須逐一建立的檔案清單。預設先合併同責任來源：lifecycle 的狀態、依賴與啟停可先同置 `manager.go`；Minecraft 的 EULA 與準備入口可同置 `provider.go`；HTTP 的 DTO、驗證和 handler 跟隨功能放在一起。禁止一個 function／一個 DTO 就一個檔案。

檔案只在下列情況分拆：獨立且穩定的政策、不同安全／副作用邊界、平台 build tags，或單一職責已難以導航。檔案很多不代表模組化，合併也不能把儲存、HTTP 和程序政策混在一起。目標檔案群如下：

| 套件 | 優先合併的職責 | 必須保留的邊界 |
| --- | --- | --- |
| lifecycle | 依賴建構參數、操作 gate、啟停、活躍狀態在 manager.go；readiness／快照另成一組 | 程序平台底層不混入 Manager；進度若只供準備使用跟準備放一起 |
| provider/minecraft | provider.go 放遊戲啟動條件與準備入口；settings.go 放 properties；rcon.go 放遊戲查詢 | managed 已有平台安裝實作維持子套件；catalog 只有因快取／上游政策獨立才另拆 |
| httpapi | instance.go 放匯入／匯出／實例設定；lifecycle.go 放 runtime／logs／啟停；settings.go 放應用與遊戲設定；java.go 放 Java API | router.go 只組合；OpenAPI 與脫敏只有政策可獨立審查才另檔，不把每個 DTO 再拆出去 |
| serverconfig／serverstate | service.go 放設定操作；store.go 放文件儲存；portable.go 放雙檔案交易 | 不為每個 mutation 開檔，不合併 service 和檔案交易的責任 |

runtime/java 與 managed 的既有檔案不機械式全併；discovery、install、catalog 的不同 I/O 與失敗模式是真實職責。合併前先確認哪些檔案只因歷次補丁而分散同一政策。

## 責任與依賴契約

### Manager 組合，不取代所有服務

- `lifecycle.Manager` 對外提供 Prepare／Start／Stop 及目前狀態；具體方法名若保留 `StartContext` 等可減少 churn，就不為美觀改名。
- Manager 持有 operation gate、活躍 process handle、stdin、等待／停止期限與準備進度。既有 instance bootstrap／definition 更新與 export overwrite 沿用原 gate／離線限制；server.properties 和 Rootlet settings 保留各自的 revision 鎖，不因這次重構擴大離線限制。移出實作不代表可繞過原本的限制。
- `app` 建立同一份 Java 服務供 lifecycle、provider 的準備能力及 HTTP 盤點使用；保留 managedDirectory 的動態讀取，不在各層各建一份預設服務。
- provider 提供遊戲條件、安裝方案、launch recipe 與遊戲操作；不持有 `*lifecycle.Manager` 或長期 server 程序。
- runtime/java 的唯讀盤點／解析與有副作用的安裝能力分開，消除目前 `provider.(JavaRuntimeInstaller)` 的隱藏安裝能力探測。只在明確 Prepare／Start 的既有流程安裝，保留 auto 與明確選擇差異。
- installer／hook 一樣使用受控 process 執行，不是只有最終 server 才需要程序所有權。失敗重試不等於整個 root 的檔案變更可回滾。

### 介面和資料型別

- 方法介面定義在消費端，例如 `lifecycle/dependencies.go`；具體 provider 與 runtime 以 Go 結構相容滿足。共享參數／結果型別放 `server` 或各功能已擁有的型別套件，使實作不需 import lifecycle 本體。
- 不設一個包辦 catalog、設定、啟停、安裝、玩家與匯出的巨大 Provider。啟動必要能力與 Minecraft 選用操作分開，HTTP 可直接接 catalog／settings service。
- 具名 struct 只在實際邊界攜帶一起使用的資料：`lifecycle.Dependencies`、`server.LaunchSpec`，以及 provider 準備 request/result。沿用現有 `Definition`、`GeneratedLaunch`、`resolvedInstanceLaunch` 的意義，不新增含大量 optional 欄位的萬用 Context。
- lifecycle 可直接使用 runtime/java 的具名 descriptor 與窄方法契約，這不等於建立具體服務；禁止的是建構 runtime 實作、依賴 Minecraft 具體實作。未有第二種 runtime 前不抽泛用 runtime registry。
- 依賴方向：`app → lifecycle + provider/minecraft + runtime/java + serverconfig`；`lifecycle → server + serverconfig + process + runtime/java 的型別`；`provider → server + process + rcon`；`serverconfig → server + packfile + store/serverstate`。provider 如需鎖定 artifact，僅使用窄條件提交能力，不拿 Store 或鎖；不做 provider → lifecycle → provider 循環。

### 準備與啟停順序

Start 保留現有順序：取得操作權 → 讀本機權威 → 檢查遊戲條件（含 EULA）→ 解析／鎖定 provider artifact → 必要 runtime 準備 → verified installer/hook 執行 → 條件提交完成結果 → 重讀並解析最終 launch → 最終目標驗證及 staging → 啟動並成功接管 → 發布活躍狀態。不可把 artifact locking 延到下載與執行之後。

Stop 使用成功 Start 時的 handle 與 stop policy，不重新依賴可被修改／損毀的設定或 Java。遊戲正常關閉要求未送達時走原 fallback；送達後仍由 Manager 等待退出與逾時升級。保留重複 Stop、Start 失敗、attach ownership 失敗的清理。

## 精簡合併準則

### 測試範圍修訂（使用者決定）

新增／調整 test case 僅針對業務規則及直接影響使用者、資料或執行安全的結果：啟停條件、runtime 選擇、重複／取消／重試、設定衝突與權威、敏感資料不得公開。不為搬檔、import、單純轉呼叫、getter 或一般欄位 mapping 增加獨立測試，也不重複測標準函式庫。結構與格式由編譯／靜態檢查處理。既有測試保留，新增 UI／平台測試不擴張；最終既有整合檢查仍用來確認相容性。

1. 不把一個呼叫再包一層，除非有真實跨界政策、必要測試替身或明確的暫時遷移用途；暫時 alias／façade 在 Task 11 移除。
2. 同一資料組若在多處大量重複逐欄 mapping，先確認模型是否相同；相同就共享具名 struct，必要的 wire 轉換只做一次。不能以 anonymous struct 大量串接或靠反射自動複製。
3. HTTP 公開投影不是普通資料複製。`publicJavaRuntime` 故意不含 executable/path/error，instance sanitization 故意刪除 provider authority；保留明確 allowlist，不直接序列化內部型別來省 mapping。
4. 不把 Java/script/exec 路徑驗證、provider 完成條件或 revision 規則硬併成泛用工廠／交易流程。相似語法不代表同一責任。
5. 搬移前後先保證測試等價，再精簡同一切片。每個合併記錄刪除的重複與保留的安全規則，不以函式更短或檔案更少作完成標準。
6. 檔案以職責分組：一起維護同一政策的來源優先合併，型別緊鄰使用它的操作。不要另做只有轉呼叫的 facade、只有 struct 的 DTO 檔或跨職責的 helpers.go／utils.go。

已確認候選：HTTP GET/POST export 的同一 preview mapping 合併成一次具名轉換；Java interfaces 從 Minecraft 移走；移除未使用的採用捷徑（如 bootstrap returnExisting 分支須先核對全部呼叫）；把全在 router.go 的 DTO／錯誤政策按功能歸檔。既有 `javaInstallationSteps` 是有內容的共用資料建構，保留；sanitization、family-specific validation 和不同條件提交不能盲目合併。

## Tasks 1–3：已落地的前置切片

1. 原有版本目錄／Java API 基線。
2. Minecraft 版本路由抽到 `internal/httpapi/minecraft_versions.go`，用替身測試 200／502／500。
3. 全部 23 個操作、OpenAPI、middleware、SPA 移入 httpapi；app 只組裝，Manager 與 HTTP 使用同一 Java 服務。狀態及實際命令證據見 checklist，不重新執行成另一組任務。

## Task 4：模型／可攜宣告純改名

**Risk:** 低，主要是 imports、fixtures 路徑及 schema 名稱意外改變。
**Files:** 移 `internal/instance/model.go`、`provider.go` 和測試至 `internal/server/`；移 `internal/manifest/instance.go` 和測試／fixtures 至 `internal/packfile/`。修改 `internal/instanceconfig/store.go`、`service.go`、Minecraft 與 HTTP 的 imports。
**Steps:** 原樣改 package/import，不改 struct 名稱、tags、診斷文案或 provider 信任政策；更新其他 Go 引用。`server` 內 artifact host/integrity 驗證明確保留為目前文件模型的既有不變量，不在此次重構抽象化。serverconfig、store 不 import provider；既有 allowlist 不因拆包而失效。未有第二種遊戲需要不同信任契約前，不增加 validator 注入機制。
**Verification:** `go test ./internal/server ./internal/packfile`；`go test ./...`。現有 golden 與 OpenAPI 測試不需改期望值。
**Completion / Re-entry:** 舊兩個 package 不再有 authored imports；若已搬完，直接核對 fixtures 與測試，不再複製一份舊型別。

## Task 5：Java 歸入 runtime 並明確注入

**Risk:** 中，盤點、版本選擇與安裝容易被混成一個帶副作用的方法。
**Files:** 移 `internal/java/` 全部來源、平台檔、tests／fixtures 至 `internal/runtime/java/`；修改 `internal/app/app.go`、`internal/httpapi/java_routes.go`、`internal/minecraft/launch.go`、`process.go`、`managed.go`。建立 `internal/minecraft/dependencies.go` 作過渡注入入口。
**Steps:** 先純搬並全量測試；再加入具名依賴集合，移除 Manager 內部重建 Java 的主接線。對 LocalInventory 與 Install 用明確欄位／契約，實作相同服務注入。把通用 Java 選擇／argv 組合移至 `internal/runtime/java/launch.go`；provider 仍提供所需 Java major，不把 Minecraft 版本政策搬進 runtime。
**Task 5 接線細化：** CLI 提前改由 `app.Open` 建構應用，透過 `NewManagerWithDependencies` 注入同一 Java 服務，避免在 CLI 先建 local-only Java、app 又建第二份。`app.New(existingManager)` 與 inventory setter 僅作相容入口，Task 11 收斂。命令資料共用 `server.LaunchSpec`，runtime 用既有 `server.JavaProcess` 承載 options；平台 target 選擇、typed capability error、root containment 與 final staging 暫留原安全檢查處，不為搬 argv 複製驗證政策。
**Verification:** `go test ./internal/runtime/java ./internal/minecraft ./internal/httpapi ./internal/app`。保留 exact major、自訂 managed directory 即時生效、明確選擇不被替換、readiness 與 Start 同 resolver、argv 順序測試；另以 installer 呼叫計數確認讀取快照不安裝。
**Completion / Re-entry:** 不再 import `internal/java`；主流程不靠 type assertion 才發現 Install 能力。重入以注入測試確認新路徑，過渡入口只留一份。

## Task 6：拆 serverconfig 與 store，先穩定交易再搬包

**Risk:** 高，跨 package 後遺失原同鎖交易、來源重驗或匯出鎖順序。
**Files:** `internal/instanceconfig/store.go`、`service.go`、`fingerprint.go`、`file_unix.go`、`file_windows.go` 及測試；目標 `internal/store/serverstate/store.go`、`mutations.go`、`portable.go` 與平台檔，`internal/serverconfig/service.go`、`fingerprint.go` 及測試。
**Steps:**
1. 在原 package 先固定 stale revision、採用來源 byte 替換、兩 caller 競爭與匯出雙重 snapshot 測試。核對所有直接存取 store 私有欄位的呼叫。
2. 單檔變更優先由 service Load → 檢查政策／計算 next → Store.Save(next, expected)；Store.Save 在自身鎖內重驗 expected、驗證 next 並原子保存，不能無條件覆寫。逐操作確認 idempotent 重試與 stale error 行為等價，不公開持鎖 callback 或 mutex／loadLocked/saveLocked。若有不能以 CAS 等價表達的檢查，保留在儲存層具名交易內，不以對外 callback 偷渡任意程式。
3. Bootstrap／匯出需本機及 portable 檔案的協同條件檢查，留在 `serverstate/portable.go` 的具名採用／匯出交易；兩把檔案鎖都由儲存層取得，沿用現有本機後 manifest 的順序。portable 編解碼呼叫 packfile，serverconfig 決定採用／覆寫政策與明確確認；儲存層在鎖內重驗本機 revision、來源 bytes、目的地 revision，負責實際替換。驗證／CAS／替換前失敗不得改寫目的檔；replace 已完成但 directory sync 失敗可能使新內容可見，保留現有錯誤契約，以重讀確認實際 revision，不宣稱所有 error 都無寫入。不得拆成兩次獨立寫入。fingerprint 演算法不改；如需在鎖內驗證 setup bytes，以 package-private 具名操作保留原規則。
4. 交易測試通過後才拆 package；Manager 暫留設定 façade 並保留原 operation gate。移除沒有呼叫端的舊分支，但保留所有錯誤語意。
**Verification:** `go test -race ./internal/store/serverstate ./internal/serverconfig ./internal/minecraft ./internal/app`。兩 caller 用同一 revision 僅一方成功；損毀本機文件不能回退 TOML；artifact／identity 不可變；completed 提交可重試；來源和匯出目的被換位時拒絕。以注入檔案操作測試替換前失敗不寫入、替換後 sync 失敗可重讀確認新 revision，不能盲目重試 Bootstrap。
**Completion / Re-entry:** service 不接觸 raw mutex，沒有第二份本機權威。已完成交易邊界就復用，不再另造 Update wrapper。

## Task 7：抽受控 process 執行，不先改 Manager 狀態機

**Risk:** 高，跨平台程序樹與 verified input 的生命週期。
**Files:** `internal/minecraft/process_unix.go`、`process_windows.go`、`verifiedexec*.go`、`hook*.go`、`finaltarget*.go`、`script*.go`；建立 `internal/process/execution.go`、`staging.go` 及相應平台實作／測試。Fabric 特定檢查暫留原處。
**Steps:** 將低階啟動、ownership attach、wait、signal、stage 資源及 cleanup 規則移入 process；以有實質狀態的 handle 表達資源，不回傳裸 `exec.Cmd` 讓每個 provider 重做 ownership。Manager 狀態轉移仍在原 package，hook／installer 改用同一受控 runner。保留 OS build tags 及超時語意，不順便改 request cancellation。
**Verification:** `go test -race ./internal/process ./internal/minecraft`。移植並保留 verifiedexec、finaltarget、hook、script／process tests；明確涵蓋預取消、忽略 signal 的子程序、成功後背景子程序回收、Start 後 attach 失敗，以及 bytes／symlink 換位。Windows tests 在 Windows 執行才算平台證據。
**Completion / Re-entry:** runner 真正負責資源取得與釋放，不是轉呼叫；未回收或未驗證的 handle 不可當成 ready。重入依測試確認已抽出的平台責任，不重寫一次。

## Task 8：抽 Minecraft provider，消除具體 Manager 耦合

**Risk:** 高，provider artifact lock 必須早於使用、安裝和最終啟動驗證不同。
**Files:** 移 `internal/minecraft/managed/` 至 `internal/provider/minecraft/managed/`；修改原 `managed.go`、`fabric_target.go`、`finaltarget.go`、`setup.go`、`settings.go`、`rcon.go` 及版本 catalog；目標 `internal/provider/minecraft/provider.go`、`preparation.go`、`catalog.go`、`settings.go`、`rcon.go`、`eula.go`、`fabric_target.go`。
**Steps:** 先搬 managed 子套件並測試，再逐項抽遊戲政策。用具名準備 request/result 整合 Java requirement、locked artifact 和生成 launch；沿用原欄位語意，不加萬用 map。Acquirer 使用 serverconfig 的窄 artifact lock 能力，完成提交由協調端觸發，不把 store 交給 provider。通用 Java/script/exec 不必是 Minecraft；保留 generic 路徑，不為它們建立虛構遊戲設定。RCON 回傳觀測值，由單一 runtime-state owner 套用。
**Verification:** `go test ./internal/provider/minecraft/... ./internal/minecraft ./internal/app ./internal/httpapi`。catalog TTL／stale／來源更換失效、properties revision、EULA、RCON fallback、各平台準備與 completed 不重跑；失敗 installer 的部分副作用不冒稱已回滾。
**Completion / Re-entry:** provider 不取 concrete Manager，不直接啟動未受控 server，不 import lifecycle；更換一個遊戲政策不需改 Java 盤點。逐能力核對是否已抽出，不整包重搬。

## Task 9：建立 lifecycle.Manager 並接線

**Risk:** 高，鎖順序、狀態轉移與停止使用成功啟動時的快照。
**Files:** 原 `internal/minecraft/manager.go`、`instance.go`、`configuration.go`、`preparation.go`、`preparation_progress.go`、`errors.go`；建立 `internal/lifecycle/manager.go`、`dependencies.go`、`snapshot.go`、`preparation.go`、`progress.go`；更新 `internal/app/app.go`、`internal/cli/root.go`、`internal/httpapi/router.go`、`minecraft_versions.go`、`sanitization_test.go`。
**Steps:** 把原 Manager 的程序與操作狀態作單一 owner 遷移。以 Dependencies 注入 state service、runtime、provider、process 能力；設定 façade 若仍必要可暫留，但禁止持有另一份 cmd/status。app 負責所有預設建構，CLI 不再自行 new Minecraft Manager。HTTP catalog／properties 直接接對應服務，啟停接 lifecycle，不建立複製整個 Manager 的巨型介面。實例定義更新和 lifecycle 共用原 gate，properties/settings 保持原更新時機。保持原 JSON DTO 語意，特別是 pending setup 仍可經 Start 自動準備。
**Verification:** `go test -race ./internal/lifecycle ./internal/process ./internal/provider/minecraft/... ./internal/serverconfig ./internal/httpapi ./internal/app ./internal/cli`。以替身 provider/runtime 驗證順序及無隱含副作用；generic script/exec 無 Java 亦可啟動；同時 Start 只有一個程序；配置 gate、停止 snapshot、失敗後狀態及清理等價。`go list -deps ./internal/lifecycle` 不得含具體 provider、HTTP、app。
**Completion / Re-entry:** lifecycle 無 `minecraftKind` 等具體遊戲分支；同一 Manager 擁有狀態與程序；Start 重新驗證，不依賴 onboarding flag。接線若已切換直接驗證，不能同時保留兩個活躍 owner。

## Task 10：精簡資料流與功能歸檔

**Risk:** 中，誤將公開 DTO 和內部模型合併而洩漏 authority。
**Files:** `internal/httpapi/router.go`、`java_routes.go`；建立 `instance_routes.go`、`lifecycle_routes.go`、`settings_routes.go`、`openapi.go`、`sanitization.go`；相關 export、schema、sanitization tests。檢視 `internal/lifecycle/snapshot.go`、`progress.go` 與 `internal/serverconfig/service.go` 的搬移後重複。
**Steps:** 先依前述職責表合併／歸檔，不要求每個建議檔名都存在。router 只保留建立／組合，功能註冊和 DTO 同區；合併重複 export preview 投影。普通資料 mapping 若可共享同一 struct 即消除雙模型；真正 wire／security 邊界保留一次具名轉換。移除一次使用、無政策的 wrapper，保留有語意的不同錯誤規則。進度 step 的固定資料可共用，不把所有 policy 分支變成 generic factory。
**Verification:** `go test ./internal/httpapi ./internal/app ./internal/lifecycle ./internal/serverconfig`。export destination present/absent、錯誤狀態碼、optional/null schema、Java 私有欄位與路徑／token 脫敏均不變。新增公開欄位必須有不洩漏測試。
**Completion / Re-entry:** 以實際刪除的重複與縮短的資料傳遞鏈作證，不以檔案數作證；舊／新投影不可並存，已合併的候選不再包第二層。

## Task 11：移除過渡入口並完整驗證

**Risk:** 中，alias 殘留或未覆蓋平台誤宣稱完成。
**Files:** 過渡 `internal/minecraft/`、`internal/instanceconfig/`、依賴 setter／alias；`internal/app/app_test.go`、`internal/cli/root_test.go`、`Makefile`、`web/embed.go`（後兩者只讀，除非驗證揭露必要問題）。
**Steps:** 移除舊 package 與 compatibility façade/setter，不留兩套啟動建構。比對全部 23 個 method/path、JSON 與 OpenAPI，確認 web authored source 不變。核對未完成平台／實機證據並記錄，不恢復 cutover 的 deferred 項目。
**Verification:** `go test ./...`；`go test -race ./internal/lifecycle ./internal/process ./internal/provider/minecraft/... ./internal/serverconfig ./internal/store/serverstate ./internal/app ./internal/httpapi`；`make test`；`go build ./cmd/rootlet`；`git diff --check`。前端 build 生成差異須檢查，不改 authored Svelte。`go list -deps` 核對方向，搜尋舊 imports 為零。
**Completion / Re-entry:** 單一 Go binary 仍包含 SPA；onboarding 完成、後續提示和 Console 操作行為未被改動；原測試和新增替身／安全測試全過。已移除的 shim 不重建。

## 無自動化環境時

保留未驗證狀態，不把檔案搬完視為完成。可在隔離 temporary root 手動比較匯入後的 API 快照與 Console 流程，使用測試程序驗證 Start/Stop，確認準備失敗仍可重試；不能用此替代 race、TOCTOU 或 Windows job 實測。瀏覽器檢查用 agent-browser，無 browser 則明確記未執行。

## Resumption

實際接線採用 `app.Open` 建構同一 root 的 state service、Minecraft provider 與 Java runtime，再注入 `lifecycle.New`；HTTP 使用具名 Dependencies，設定與 catalog 直接接 provider。`internal/provider` 現在有真實的共享 request/result 與能力契約，不是空 namespace 或 registry。runtime 依賴在 Manager 建構後固定；舊建構／替換方法只保留為 test fixture vocabulary，不屬於產品 API。指紋與 portable 雙檔交易跟隨儲存安全邊界留在 serverstate。

已識別的既有跨程序鎖／持久化程序接管／真實 installer 與 Windows 實測問題不在本重構擴張處理；本計畫的實際完成證據、限制和下一步以 checklist 為準。

按 checklist 選一項 runnable task；Task 4 起每項完成後才記錄實際命令結果。遇到介面必須依賴上層或交易不能保持原互斥時先修本計畫，不靠散落 wrapper 解決。尚未開始的 Tasks 不因規劃文件存在而標為完成。

每個 Task 除列出的定向測試，結束都要 `go test ./...`，不只測搬移目的套件。使用前確認 `/tmp/opencode` 目錄：Task 7 執行 `GOOS=windows GOARCH=amd64 go test -c -o /tmp/opencode/rootlet-process-windows.test.exe ./internal/process`；Task 8 執行 `GOOS=windows GOARCH=amd64 go test -c -o /tmp/opencode/rootlet-managed-windows.test.exe ./internal/provider/minecraft/managed`；Task 9 執行 `GOOS=windows GOARCH=amd64 go test -c -o /tmp/opencode/rootlet-lifecycle-windows.test.exe ./internal/lifecycle`。這僅為編譯證據。以 `go list -deps` 檢查 lifecycle 無具體 provider／HTTP／app，provider 無 lifecycle，store/serverconfig 無具體 provider，process 無 Manager／HTTP，runtime/java 無 Minecraft。各命令結果寫入 checklist，無法執行就不宣稱完成。
