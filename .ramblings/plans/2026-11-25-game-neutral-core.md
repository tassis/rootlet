# Game-neutral Core and Wizard Maintenance Plan

**Goal:** 讓核心只處理共用文件、儲存與生命週期；由 kind 選定的 provider 擁有遊戲設定、驗證、wizard 資料與遊戲能力，前端保留適配介面。
**Current Risk:** 高。Minecraft 仍滲入 packfile、server 模型、本機 JSON 驗證、lifecycle 快照及 HTTP／前端；只搬解析器會留下未驗證 payload、雙重規則與不相容文件。遊戲測試也仍透過 lifecycle 私有欄位耦合實作。
**Approach:** 按已確認的格式與編輯邊界，加法式建立無循環的 provider codec／wizard 資料接縫，先移走 lifecycle 的遊戲測試，再以一個 backend checkpoint 同步切換模型、packfile、儲存與 lifecycle。之後接通用 API 和前端，最後刪除舊模型。測試不因遷移而公開內部欄位；每個完成切片可編譯，但格式／API 與內嵌 UI 必須同批完成才視為可交付。
**Verification Strategy:** 僅新增／調整業務與操作安全測試：解碼合法性、初始化權威、immutable identity、參數完整性與合法性、平台重建草稿、cache 失敗與啟停結果。保留既有有價值的回歸案例，合併重複測試；格式／依賴用編譯與靜態檢查，不另寫結構測試。最後執行 make test 與受影響套件 race tests。

---

**Execution State:** `.ramblings/checklists/2026-11-25-game-neutral-core.yaml`
**Planning Input:** `.ramblings/briefs/2026-11-25-game-neutral-core.md`

## 範圍與既有工作

- 這是新的語意／資料契約切換，不重開已完成的 backend-boundaries checklist，也不把該計畫的測試當成本計畫的完成證據。
- Product Foundation mission 保持 paused，Instance Declaration Cutover 的 deferred 工作不因此恢復或結案。
- 執行進度以 checklist 為準，規劃內容本身不代表完成證據。不做 commit、push 或 publication。
- Rootlet 仍管理一個 root／一個 owned server process，維持單一 Go binary 與靜態 SPA。
- 不提供 reset、清理、遊戲／平台更換、world 轉換、檔案遷移。使用者自行刪檔；缺少本機權威時才可走首次初始化。已有但損毀或不支援版本的文件不能被當成不存在。
- 不重設計現有 onboarding 完成後的導航與提示；本計畫只替換資料來源、選項與提交契約。
- 前端可有 Minecraft 適配頁面／group；後端 provider 以外不得再判斷 Minecraft、Fabric、Forge 等具體遊戲資訊。
- Java、script、exec、OS process groups／Jobs 屬於執行技術，不是遊戲。保留有用途的 runtime 與共用 typed process spec，不因去 Minecraft 耦合把它們全改成 map。

## 已確認的決策

使用者已確認下列決策，不再以格式升版、日常編輯或步驟政策作實作阻擋。Task 1 仍須記錄當前基線，不因決策定案而視為已完成。

| 決策 | 已定案 | 保留界線 |
| --- | --- | --- |
| D1：格式及相容性 | 尚未 release，直接修改開發期格式，沿用 `schema_version = 1` 與本機 `formatVersion = 2`，不升版、不做舊形狀相容／遷移或雙寫。Local shape 按 common/config/providerState 分離實作，不需另加升版流程。 | 舊形狀若不符合新 validator，回欄位／格式診斷並保留 bytes；不能因版本號仍相同就接受、默默改寫、刪檔或回退。新輸出只使用 kind 同名 table。 |
| D2：初始化後可編輯範圍 | 名稱、記憶體、argv 等日常 metadata/runtime 參數允許修改；遊戲身份與 platform 等 provider identity 固定，不把整份 Definition 鎖死。 | 依 provider/runtime 支援範圍驗證變更，保留原操作 gate。已採用 setup input、locked artifact 與 server-owned providerState 不是可任意提交的 runtime 參數。無 reset／平台更換路徑。 |
| D3：參數收集與驗證 | 前端管理 wizard 畫面與順序，後端不管理步驟、不驗證瀏覽／填寫先後；只檢查目前參數是否足夠且合法。 | 不設 stepId／allowedSteps／步驟 session。取得依賴選項前需要的參數是資料依賴，不是步驟限制；提交時重驗所有必填與跨欄位規則。 |

## 資料與 API 契約

### 1. Portable envelope 與 provider payload

```toml
schema_version = 1
kind = "minecraft-java"
name = "Pack Server"

[setup]
mode = "managed"

[minecraft-java]
version = "1.21.1"
platform = "fabric"
platform_version = "0.16.9"

[process.java]
jvm_args = []
args = ["nogui"]
```

- packfile 只理解 schema、kind、name、setup、process 和 TOML 語法；把同一份讀取結果的 bytes 與通用 envelope 交給所選 codec。
- Dispatch 固定順序：解析 root/common → 驗 kind 語法與保留名稱 → lookup → 只取 root[kind]。該 key 存在時必須是 table；不存在與空 table 不混同，是否必填交 codec 判斷。其他非共用 root key/table 全部回 unknown-field。Codec 收同一份 bytes 與已驗 envelope/kind，不收來源路徑；Encode 僅回傳選中 kind 的 payload，由 packfile 組裝 root 並檢查碰撞。
- 遊戲 table 名稱等於 kind。禁止 kind 與 `schema_version`、`kind`、`name`、`setup`、`process` 等共用 root key 衝突；未知 root table 回診斷。table 是否必填由該 codec 決定，純 generic process 可以沒有額外設定。
- 保留完整來源 bytes 即可，不以 regex／字串切片抽 TOML table。BurntSushi TOML Primitive 可留在 packfile 內部，不能出現在 lifecycle／runtime 的介面。
- codec 接收來源 bytes 的 immutable string snapshot；共用／provider 定義以 DefinitionSnapshot 保存序列化資料與 decoder 提供的 declared-field provenance，解開時取得獨立 slices/pointers。這能區分 omitted stop 與 explicit empty stop，也避免 codec 改寫身份／revision 比較基準。Local state 的驗證輸入同樣用 immutable JSON string；輸出由 consumer snapshot 後再驗證／保存。
- 本機 Definition 建議以 `kind` 加單一 `config: json.RawMessage` 保存**選定 provider 的 canonical config**；TOML 的 kind-keyed dict 不需要在記憶體到處再複製一份。provider 的內部狀態放 Local 的獨立 `providerState`，普通更新請求不能寫它。
- 本機資料明確區分 common envelope/process、canonical provider config、core-owned local runtime/process state，以及 opaque providerState。Client 永不提交 providerState；provider 只根據當前 canonical snapshot 與 operation result 提議下一狀態，由 serverconfig 持 expected revision 唯一提交，Store 每次 Load／Save 重驗 config/state 配對。Start 不使用 portable bytes 或公開 view 當執行權威。
- Task 5 實作細化：artifact ID／URL／integrity 與 Java generated launch 是共用 acquisition/runtime 記錄，保留在 typed local.setup.managed，不在 providerState 再複製一份。Codec local-policy 取得 immutable `{managed,data}` 投影，InitializeLocal 回具名 ProviderLocalState，storage 將共用 Managed 與私有 Data 各保存一次；URL allowlist／artifact 語意仍只由遊戲 provider 判斷。providerState 固定輸出 null 或 provider 驗證過的 payload，普通 runtime 更新 DTO 不含此欄位。
- codec 使用具名 provider struct 解碼／驗證；RawMessage 只是跨邊界載體，不代表跳過 unknown-field、型別或身份檢查。不保存原始 TOML 當第二份執行權威，也不承諾原格式／註解 round-trip。
- Decode／Normalize 的具名結果同時包含 normalized common envelope/process 與 canonical provider config，讓 provider 能補上遊戲慣用 stop 等預設；packfile 必須重驗 normalized common 欄位再採用／匯出，provider 不可改 kind 或覆寫明確指定的共用值。原始來源 snapshot 視為不可變，不得由 codec 改寫供 revision／來源重驗使用的 bytes。
- 匯出由共用 envelope 加 provider 編碼結果組成，不能把內部 local state、artifact URL、host path 或安裝紀錄帶入 portable 宣告。

### 2. 依賴方向，先避免循環

- `server`：共用資料與最小 codec value contract，不 import packfile、store、provider 或 lifecycle。
- `packfile → server`；`store/serverstate → server + packfile`。兩者接收 lookup／codec 依賴，不能 import `internal/provider`，因為該套件目前反向使用 serverstate 型別。
- 因此 low-level `DeclarationCodec`／本機 payload validator 的簽名放在 `server`，只使用 bytes、共用 envelope、診斷與 canonical payload；不得引用 `serverstate.Document`。檔案交易仍由 store 持有鎖。
- 建構順序固定為 rootless `minecraft.NewCodec()` → codec lookup → `serverstate.New(root, lookup)` → serverconfig/cache → root-scoped operational provider services。Codec 不帶 root、不查網路、不取 Store callback；wizard/catalog 與安裝／Console services 另行注入，避免以建構 closure 隱藏循環。
- 採用時需雜湊的 hook／bundled installer 由 storage 根據中立 input requirements 讀取、驗證並提供具名 verified input snapshots（relative path、digest 等）給 codec 產生 local payload；codec 不自行開檔。來源與 setup input 的第二次重驗仍由 storage 交易完成。
- `serverconfig → server + store`：做 revision、一次採用及更新入口，遊戲身份／provider state 的合法轉換交給 codec policy。
- `provider/minecraft` 實作 codec、wizard、catalog、能力與 runtime requirements；`lifecycle` 透過注入的能力取得結果，不能 type assert Minecraft 型別。
- `app` 明確建立 root-scoped provider services 與 kind lookup。可使用固定 map／closure，不加動態外掛發現或通用 registry 框架。純 generic process 使用已知的通用處理器，不偽裝成 Minecraft。
- 未初始化時 wizard 可查詢已支援 kind；實際初始化後，操作 provider 必須由本機 kind 決定，不能由 request body 另選一個覆蓋。Start 對選定 services 取 operation snapshot，Stop 使用成功 Start 時的 snapshot。

### 3. 通用 wizard API

目標端點（不保留 Minecraft URL 作永久 alias）：

| 端點 | 責任 |
| --- | --- |
| `GET /api/v1/providers` | 已支援的 kind、label 與公開能力，不含內部建構資訊。 |
| `POST /api/v1/onboarding/describe` | 接收 `kind` 與目前完整的 draft（可未填完）；回傳 groups、fields、options、missingParameters／diagnostics、canSubmit、catalog 狀態。Group／field 的排列是呈現提示，不代表後端步驟狀態。 |
| `POST /api/v1/instance/bootstrap` | 保留 root／upload 的明確採用；新增 guided source 接收結構化 draft，由後端 codec 正規化並提交，不再由 browser 拼 TOML 當必經流程。 |
| `GET/PUT /api/v1/instance/provider` | 目前實例的公開 provider 設定視圖及已允許的日常設定更新；PUT 需其設定 revision，不接受內部 providerState。 |
| `POST /api/v1/instance/actions` | 目前 provider 公開允許的具名 action，例如接受 EULA；provider 檢查 action 與具體 payload，不是任意 method RPC，也不接受任意下載 URL 或 executable。 |

Start／Stop／Prepare／logs／runtime 保留通用用途；Java API 是 runtime 能力，無需為了沒有遊戲 URL 而再改名。移除 `/api/v1/minecraft/versions`、`/api/v1/setup/eula` 與舊遊戲 settings 接線；provider 內部可保有 Minecraft 命名函式，HTTP 核心不可 import Minecraft 實作或錯誤型別。

- `describe` 是查詢：可讀取／快取 catalog 與必要 root 偵測，不採用、不安裝、不跑 hook、不接受 EULA、不啟動。只回傳資料，不回傳可執行 UI 程式碼、任意元件路徑或 workflow 腳本。
- Describe 先判斷資料依賴；缺少取得相依 options 所需參數時，不發該 catalog 請求，回傳需要的參數資訊。Unavailable 以可重試狀態／診斷呈現，不偽裝成空 options 或已選值無效；submit 所需信任 snapshot 不可用則可重試失敗且零寫入。
- 前端保存 draft 並管理畫面流程。Describe 接受任意填寫順序的部分資料，正常未填完回 200 加 missingParameters／diagnostics 和 canSubmit=false；不因順序回 409，不設 blocked steps 或後端頁面歷史。409 保留給已初始化、revision 衝突等實際業務衝突。
- guided submit 忽略 client 的「完成」旗標，重驗完整草稿、provider payload、目前 root 與 local authority。已初始化一律拒絕再次 bootstrap。
- 前端適配元件可以依 kind／group 呈現，但版本相容性、選項與預設值只由 provider 提供。欄位種類限當前需要的 text/select/number/boolean/argv 等，不先做任意 schema renderer。
- 平台在**未提交草稿**變更時，丟棄整份 Instance draft，僅用新選擇建立全新初始草稿；不搬移舊的名稱、heap、argv 或其他設定。已初始化沒有平台切換入口，也沒有 reset API。
- 全草稿重建也清除 derived options、diagnostics、touched/dirty、preview、catalog revision、前端導航狀態及 draft-scoped errors。提交 bootstrap 開始後凍結 kind/platform 並禁止切換；不得以「忽略晚回覆」假裝取消已送出的採用。提交成功必須進入 initialized；回應遺失時重讀本機 authority 確認，不盲目重送。
- 所有 draft-scoped 非同步結果與其錯誤都檢查 generation，包括 describe、catalog、preview、root detection、validation；不是只保護版本選項。已送出的 bootstrap 受上述凍結／成功確認規則處理，不當成可任意忽略的查詢。
- Provider actions 明確禁止 reset、cleanup、migration、kind/platform switch 與刪檔，不能藉由通用 action 入口繞過非目標。

### 4. Cache 與可信狀態

- cache 儲存 provider catalog snapshot，以 kind／平台／遊戲版本及目錄來源區分；`revision` 對應回覆使用的 snapshot。它不是 wizard session、提交授權或唯一的草稿來源。
- 維持 provider TTL／stale fallback；回覆區分 fresh、stale、unavailable，查詢失敗不能偽裝成空清單。snapshot 欄位只含公開 metadata，不含 token、private path 或任意可執行下載資料。
- 同一使用者操作以同一 snapshot 計算相容選項，不拼接彼此不一致的舊／新目錄。上游缺失時可顯示舊資料，但不自動換掉已選精確版本。
- submit 時不得只比對 cache revision 就放行，仍做語意／trust 驗證；snapshot 不可用時回可重試錯誤，不悄悄換版本。Start 保留 locked artifact 在下載／執行前固定、verified staging、完成條件提交的既有順序。
- `web/src/lib/managed-version-catalog.json` 若仍作 maintained source，轉由 provider 的具名資料資產擁有，不在前後端各維護一份相容性規則。

## 測試所有權（使用者明確要求）

| 責任 | 測試位置 |
| --- | --- |
| 通用 lifecycle 順序、互斥、取消與 owner | `internal/lifecycle/*_test.go`，只用 fake provider／runtime，不 import 具體遊戲。 |
| Minecraft／Fabric／Forge／NeoForge 的設定、版本、準備、closure、live probe | `internal/provider/minecraft/` 或 `internal/provider/minecraft/managed/`。 |
| 真實 provider + Manager + state + process 的跨層業務 | `internal/integration/`，使用 public API／constructor dependencies。 |
| store CAS、portable 採用與 bytes 權威 | `internal/store/serverstate/`。 |
| Java 選擇與 argv、通用程序執行 | `internal/runtime/java/`、`internal/process/`。 |

`fabric_live_test.go` 不得留在 lifecycle。`managed_test.go` 不整包照搬成另一個私有欄位測試：按實際規則拆到 provider 或 integration。`provider_helpers_test.go` 的 Minecraft 建構、型別斷言與 fixture setter 一起移走；不能靠 fake file 名稱保留具體 provider import。

新增 test case 只驗證業務結果，不測檔名、import 數量、getter、單純 struct mapping 或標準庫；依賴方向以 `go list`／搜尋檢查，不另外寫結構 assertion。移動案例不得重複覆蓋多層同一規則，也不能刪掉「未提交不安裝」「失敗不冒稱完成」「衝突不覆寫」「取消回收程序」等原有業務證據。

## Task 1：核對已定契約並記錄基線

**Risk:** 中，實作誤沿用舊的升版或步驟驗證設計。
**Files:** 讀本 brief、`internal/server/model.go`、`internal/packfile/instance.go`、`internal/store/serverstate/store.go`、`internal/httpapi/router.go`、`web/src/lib/api/rootlet.ts`；修改本計畫與 checklist 的 decisions。
**Steps:** 以已定案 D1–D3 核對 envelope／local／公開 payload、錯誤分類與上述端點，移除步驟狀態與升版設計。列出舊形狀驗證診斷及名稱／heap／argv 等可改範圍，不引入 reset。記錄 `go test ./...` 與 `npm test`（web）現況，既有失敗另列不得覆蓋。
**Verification:** 比對每項已決需求都有後續任務；基線命令結果寫 checklist，這不是新增 test case。
**Completion / Re-entry:** 已定決策落入契約且有當前基線；不重新要求已回答的決策，也不把先前計畫的測試當成本次基線。

## Task 2：建立中立的資料與 codec 接縫

**Risk:** 高，store ↔ provider 循環與 opaque payload 漏驗。
**Files:** 修改 `internal/server/model.go`、`internal/provider/contracts.go`；建立 `internal/server/codec.go`、`internal/provider/wizard.go`（若同職責可合併既有檔），修改 `internal/app/app.go`。
**Steps:** 定義 canonical config／server-owned local payload、provider-neutral diagnostics／view／runtime requirements，以及不帶 storage 型別的 codec。現有 Definition 暫作遷移輸入，不能建立第二個可寫 store。定義 lookup 注入接縫，不讓 store import provider root；app 的實際 lookup 值待 Task 3 的 rootless codec 可用後與 Task 5 constructor 一起接線，不能先塞 fallback provider。具名 struct 攜帶 draft／describe／commit 相關資料，不包含步驟編號、可達步驟或頁面歷史，拒絕 giant any context。
**Verification:** `go test ./...`；`go list -deps ./internal/server ./internal/packfile ./internal/store/serverstate` 確認無 provider 實作或 lifecycle 循環。只在 codec 掛接時新增跨 kind／未驗證 local 的業務拒絕案例，不測 interface 本身。
**Completion / Re-entry:** 具體 provider 可以實作契約而不要求核心認識 Minecraft 型別；已存在同意義型別就整合，不多包一層 alias/wrapper。

## Task 3：加法式建立 Minecraft codec 與 wizard 規則

**Risk:** 高，遺失既有 platform／Java requirement／stop default 與 trust 規則。
**Files:** 建立 `internal/provider/minecraft/config.go`、`wizard.go`、`config_test.go`；修改 `provider.go`、`plan.go`、`preparation.go`、`staging.go` 及 `managed/contract.go`；讀 `internal/server/provider.go` 的 allowlist／artifact 規則作行為基準，舊 consumer 在 Task 5 切換後才移除。由 `web/src/lib/managed-version-catalog.json` 建立 `internal/provider/minecraft/catalog-data.json` snapshot，舊 frontend 資產在 Task 7 同批刪除。
**Steps:** 將原 rawMinecraft、型別／值／跨欄位檢查、Minecraft Java family 限制、隱含 stop 預設與 provider localState／identity validator 實作成 rootless codec。此步先新增可用實作，不刪仍被舊 packfile／server model 消費的型別；在 Task 5 同步切換後才移除舊路徑。Decode 使用 packfile 同次讀取的 source，不重開檔；Encode 只輸出選中 kind table。Provider Describe 僅按目前參數回覆受限欄位、選項及完整性／合法性診斷，不擁有 wizard 步驟，純查詢不安裝／寫入。Catalog 資產先建立 provider-owned snapshot；舊前端資產僅作 readonly 遷移副本維持可建置，Task 7 刪除，不做兩份長期更新。
**Verification:** `go test ./internal/provider/minecraft/...`；`go test ./...`。保留原 valid/invalid platform、精確版本、unknown field、blocked Java requirement 與信任拒絕案例；補 describe 缺參數、不同填寫順序下等價參數結果一致、fresh-stale-unavailable 的業務案例，使用 fake transport 不碰 live 網路。
**Completion / Re-entry:** 新 codec 可獨立使用，legacy caller 尚未切換的區域明確列入 Task 5；此時不宣稱已去除所有重複規則，不建立另一個可寫 store。重入按接縫核對，避免重造 parser。

## Task 4：先將測試按職責歸位，解除遊戲私有耦合

**Risk:** 中，直接搬私有欄位測試會迫使暴露內部，或為了搬移刪掉關鍵業務斷言。
**Files:** `internal/lifecycle/fabric_live_test.go`、`managed_test.go`、`console_test.go`、`launch_test.go`、`manager_test.go`、`finaltarget_test.go`、`provider_helpers_test.go`；目標 `internal/provider/minecraft/fabric_live_test.go`、`preparation_test.go`、`console_test.go` 與 `internal/integration/managed_lifecycle_test.go`、`minecraft_console_test.go`、`instance_authority_test.go`。
**Steps:**
1. Fabric live closure case 放 provider，維持原 opt-in，不在預設測試跑 live 網路。Java 本身的選擇／argv 規則歸 runtime/java；Minecraft 所需 major 與 loader rule 歸 provider。
2. managed_test 的安裝／相容性／artifact 規則移 provider；需完整 Manager 的公開 Prepare／Start／重試案例移 integration，避免在兩層重複同一批 assertions。
3. console 玩家 parser 移 provider；完整 RCON-only 觀測／owned-stop 拒絕留 integration。finaltarget 的 Fabric／Vanilla 特例移 provider／integration；通用 exec/script/argfile verified staging 留 process／通用 lifecycle。
4. 移走 provider_helpers 的真實 Minecraft 建構、`m.game.Preparer.(*MinecraftProvider)` 及 fixture setter。Lifecycle unit fixture 僅 fake provider，私有 gate／log 演算法測試若是通用可保留；跨層驗證改用 constructor dependencies、State service、公用 Snapshot／Prepare／Start／Stop，不新增 exported testing internals。
**Verification:** `go test ./internal/lifecycle ./internal/runtime/java ./internal/process ./internal/provider/minecraft/... ./internal/integration`；`go test ./...`。靜態搜尋 lifecycle（含 tests）無具體遊戲 import 或 Fabric／Forge fixture；這是檢查，不是新增結構 test case。
**Completion / Re-entry:** 在 backend model cutover 前，沒有 fabric_live／managed 遊戲專屬測試留在 lifecycle；原業務斷言改用 provider public staging/closure 或 integration 的公開 Manager 流程，有新歸屬且只測一次。不得把原 lifecycle 私有 helper 搬到 provider 作捷徑；已歸位案例不再複製。

## Task 5：Backend 同批切換 packfile／儲存／mutation 與 lifecycle

**Risk:** 高，是一個需全 consumer 同步更新的 backend build checkpoint，不能只改 store struct。
**Files:** 修改 `internal/packfile/instance.go`、`instance_test.go`、`testdata/valid/managed-minecraft.toml`、`testdata/export/managed-minecraft.toml`；`internal/store/serverstate/store.go`、`portable.go` 與 tests；`internal/serverconfig/service.go`、`service_test.go`；`internal/server/model.go`；provider codec、`internal/app/app.go`、當前 `internal/httpapi/instance.go`／`lifecycle.go`／`settings.go` 的資料型別引用及相應 app tests。新增文件 fixtures 放在相應套件 `testdata/`，按 Task 1 固定版本。下列 storage 與 lifecycle 兩部分共同構成一個 build checkpoint；兩部分完成前不能標示本 task 完成。
**Steps:**
1. packfile 以 kind 對應 root dict，通用驗證與 provider decode 合成診斷；共用 defaults 在 provider 補完後仍須重驗，不讓 provider defaults 繞過路徑／process 規則。
2. Store／Portable 透過 low-level codec lookup 驗證載入與保存的 config/localState；保留 schema 1／format 2，直接採新形狀，沒有舊形狀 decoder／遷移或雙寫。未知 kind、不支援的版本或不符合新 validator 的 local 都保留 bytes 並拒絕採用／執行；相同版本號不代表內容合法。真正不存在才可 Bootstrap。程式內過渡接線只存在當前切片。
3. 保留本機後 portable 的鎖順序、來源 bytes／setup digest 重驗、revision 原子寫入與 replace 後 sync 失敗需重讀的語意。codec 的 locked validation／local initialization 是本機純操作，不得在持鎖 callback 中查網路或執行安裝。
4. Serverconfig 仍擁有明確採用／更新／CAS；provider 宣告哪些 identity 不可變及何種結果可提交。用 generic revision-bound transition 固定 artifact input、提交準備完成，provider 不能拿 raw Store 寫入或 client 不能冒充 local state。
5. guided initialization 直接用結構化資料經相同 validator／adoption 交易提交；root/upload 保留單次檔案快照途徑，不經前端生成 TOML。不新增 reset／migration API。
**Verification:** `go test ./internal/packfile ./internal/store/serverstate ./internal/serverconfig ./internal/provider/minecraft/...`；接著完成下列 lifecycle 切換及全部 Go consumer 後，才執行 checkpoint 的 `go test ./...`。業務 cases：合法匯入／匯出、錯 kind table、不合法 provider config/local、已初始化拒絕再次採用、身份不可改、同 revision 競爭僅一方成功、本機損毀不回退、來源被替換拒絕。
**Completion / Re-entry:** 只有一份持久化權威；每次讀寫都經 provider 語意檢查。版本號未增加，不相容舊形狀的 bytes 原樣存在且有驗證診斷，不偷偷轉換；已切換 fixture 不重生成以掩蓋錯誤。業務測試同時證明 runtime 欄位可更新而 provider identity 不可改。

### 同一 Task 5 checkpoint：Lifecycle 只消費通用結果

**Risk:** 高，generic view 不能遺失準備／owned-process 與 stop snapshot 的差異。
**Files:** 修改 `internal/lifecycle/instance.go`、`configuration.go`、`preparation.go`、`manager.go`、`console.go`、`launch.go`、`finaltarget.go`；`internal/provider/contracts.go`；`internal/provider/minecraft/provider.go`、`console.go`、`preparation.go`；`internal/runtime/java/launch.go` 的共用資料引用。
**Steps:** 移除核心對 Definition.Minecraft、平台、玩家 list 指令與 EULA 的判斷。Provider 回傳通用 readiness／公開 details／runtime requirement／launch recipe；generic process family 仍由 runtime/process 驗證。觀測到遠端 online 不等於擁有程序；遊戲 Console 的 parse/list 行為由 provider 處理。Provider services 由 validated kind lookup 選擇，operation 和成功 Start 保存服務快照；Stop 不重讀可變宣告或接受 body 改 kind。完成提交依本 task 的 generic transition，保留 prepare/start gate 與取消後清理。Task 4 已移出的遊戲案例在 provider／integration 同步更新，不能為了編譯再搬回 lifecycle。
**Verification:** `go test ./internal/lifecycle ./internal/process ./internal/provider/minecraft/...`；`go test ./...`。Lifecycle 用 fake codec/provider 證明不同 kind 經同一流程、參數或執行狀態不允許時不啟動、只讀不安裝、取消不產生程序、重複啟動與停止 snapshot 不變；不新增 Minecraft fixture 到 lifecycle。
**Completion / Re-entry:** lifecycle 不需要具體遊戲 config 型別或名稱，仍只有一個 process owner；已遷移的公開 view 不再添加反向 Minecraft type assertion。

## Task 6：通用 HTTP 契約與公開投影

**Risk:** 高，Opaque JSON 若直接公開會洩漏 local authority，通用 action 若不 allowlist 會變任意 RPC。
**Files:** 修改 `internal/httpapi/router.go`、`instance.go`、`lifecycle.go`、`settings.go`、`java_routes.go`、`sanitization_test.go`；建立 `internal/httpapi/onboarding.go`、`provider.go`；移除 `minecraft_versions.go`／`minecraft_versions_test.go` 的舊 route 測試，保留有意義案例於 `onboarding_test.go`／`provider_test.go`。修改 `internal/app/app.go`、`app_test.go`。
**Steps:** 接上目標端點，公共 API 的 provider config／details 只能來自 provider 的明確公開投影，不能直接序列化 persisted local payload。移除共用 HTTP 對具體 provider 型別／錯誤的 import，provider 轉成通用 invalid/conflict/unavailable/integrity/internal 分類與安全訊息。Instance action 的 kind 只取本機；無 action capability 就拒絕。Java runtime 端點保持技術中立用途。更新 OpenAPI，未知 provider 部分用明確 opaque object 契約，不謊稱核心仍知道 Minecraft schema。
**Verification:** `go test ./internal/httpapi ./internal/app`；`go test ./...`。只測缺參數／不合法參數的提交拒絕、任意填寫順序不被阻擋、runtime 更新與固定 identity、讀查無寫入／安裝、錯 kind／未授權 action、設定衝突、敏感欄位不公開；不為每個 DTO mapping 加單獨案例。檢查舊 API 不再被呼叫或誤回 SPA HTML。
**Completion / Re-entry:** 無 Minecraft URL 或核心遊戲錯誤映射；舊 API 移除是本次刻意契約切換，不再聲稱保持原 23 個操作完全一致。正式交付須等 Task 7 同批完成。

## Task 7：前端消費 wizard 資料，保留遊戲適配介面

**Risk:** 高，舊平台值／晚回覆請求可能污染新 draft，UI 仍可能保留第二份規則。
**Files:** 修改 `web/src/lib/api/rootlet.ts`、`rootlet.ts`、`onboarding-flow.js`；建立 `web/src/lib/onboarding-draft.js` 與 `onboarding.ts`（型別可併入既有同職責檔）；修改 `web/src/lib/components/InstanceOnboarding.svelte`、`InstanceManifestDialog.svelte`、`QuickSetupDialog.svelte`、`PreparationPreviewDialog.svelte`、`web/src/routes/+layout.svelte`、`web/src/routes/instance/+page.svelte`、`web/src/routes/configuration/+page.svelte`。移除 `minecraft-versions.js`、`managed-versions.js`、`onboarding-declaration.js` 的舊資料權威／TOML builder；將仍有用的遊戲呈現適配放 `web/src/lib/providers/minecraft.ts`。
**Steps:**
1. 先載入 svelte-code-writer 與 svelte-core-bestpractices，依 repository 指示使用 Svelte MCP list-sections／get-documentation，閱讀 runes、props、async effect／取消、SvelteKit navigation；才分析／修改 Svelte。每個改過的 Svelte 檔跑 autofixer 到無問題。
2. 新 API types／wrapper 對應 describe／guided commit／provider action；前端保存 draft、自行實作畫面與導航順序，使用 provider 的 groups／fields／options，不傳 stepId。不根據 server 字串載入任意 component/module；適配元件由前端靜態選擇。
3. kind／platform 選擇改變時增加 draft generation，清空整份未提交 Instance 及其 options、diagnostics、dirty/touched、preview、cache revision、前端導航狀態、errors；只以新選擇建立初始值。取消／忽略前一 generation 的 draft-scoped 回覆，不能把舊值或舊錯誤放回新表單。提交開始後凍結 kind/platform；成功回覆進 initialized，不能以 generation 判為可忽略。回應遺失時重讀 authority，不盲目重送；後退與填寫順序不交給後端管理。
4. 移除瀏覽器端相容性 catalog 和 canonical TOML 生成；既有 root/upload import preview 仍可用。不存在／不支援的 kind 顯示診斷而非假裝完成。已初始化 UI 不提供平台變更或 reset，D2 的日常欄位遵守所選政策。
5. 完成後維持既有導航與提示；狀態查詢失敗與實際初始化失敗分開，不以 stale snapshot 讓已提交實例重新 onboarding。
**Verification:** 修改 `web/test/onboarding-flow.test.js`，將 `minecraft-versions.test.js`、`managed-versions.test.js` 的業務規則移至 provider 測試後移除重複；`onboarding-declaration.test.js` 改為 `web/test/onboarding-draft.test.js` 的草稿／提交案例。執行 `npm test`、`npm run check`、`npm run build`（均在 web）。只新增全草稿重置、晚回覆不污染、缺參數診斷、可編輯 runtime 與固定 identity、無隱含初始化／啟動的業務案例，不測純 types／欄位複製或後端步驟狀態。
**Completion / Re-entry:** 前端不再有獨立的版本合法性真相，能用適配介面完成 generic API 流程；舊 builder／endpoint 無呼叫端才刪除。重入從 draft／API 契約核對，不再造另一套 phase engine。

## Task 8：收斂舊模型與遷移接縫

**Risk:** 中，遷移 alias 留下第二份模型，或只通過單元測試卻沒有完整接線。
**Files:** 上述 touched packages、`internal/server/model.go`、`provider.go`、`internal/app/app.go`、`web/src/lib/api/rootlet.ts`；只讀 `Makefile`、`web/embed.go` 及原 mission/checklist。
**Steps:** 刪除已無呼叫端的舊 Minecraft model、IsMinecraftJava、host allowlist、舊 HTTP adapters／格式雙寫與前端 catalog；不保留 core → provider 的反向 alias。記錄最終 API／文件版本與原資料處理方式，不改原 mission deferred 狀態。
**Verification:** `go test ./...`；`git diff --check`；靜態核對遷移用 alias／舊 API／舊 frontend catalog 無呼叫端。
**Completion / Re-entry:** 核心不保留 Minecraft 反向 alias，沒有雙寫或第二份規則來源。已刪除的過渡層不再重建。

## Task 9：驗收同一 binary 與完整業務流程

**Risk:** 中，單元通過不代表 frontend/backend 契約已一起切換。
**Files:** 讀上述整合後的 app／HTTP／provider、`web/embed.go`、`Makefile`；將實際命令與限制寫入本 checklist。
**Steps:** 執行既有整合檢查與下列業務矩陣；確認 schema 1／format 2 未升版、新形狀可用、不相容舊形狀仍有診斷且不被覆寫，確認 runtime 日常更新可用且不存在 reset、清理或平台變更操作。
**Verification:** `make test`；`go test -race ./internal/lifecycle ./internal/process ./internal/serverconfig ./internal/store/serverstate ./internal/provider/minecraft/... ./internal/integration ./internal/app ./internal/httpapi`；`go vet ./...`；`go build -o /tmp/opencode/rootlet-game-neutral ./cmd/rootlet`（先確認 temporary 目錄）；`git diff --check`。依賴檢查：`go list -deps ./internal/server ./internal/packfile ./internal/store/serverstate ./internal/lifecycle ./internal/httpapi`，各核心包及其 tests 不依賴具體遊戲實作；app／integration／frontend adapters 除外。
**Manual Business Check:** 用 agent-browser 對隔離 root 做一次小矩陣：既有 Pack root/upload 明確採用；guided 平台變更整份重填且不被舊回覆覆蓋；describe 不執行安裝；完成後回原有流程並能在 Console 明確 Start。另驗既有本機 authority 不能再次初始化，移除本機文件由操作者在測試目錄外部完成，不呼叫不存在的 reset API。不做視覺／CSS 截圖回歸擴張。
**Completion / Re-entry:** 核心與 lifecycle tests 都遊戲中立，完整初始化／查詢／啟停可用；格式／API／UI 同批收斂，無新刪檔或切換能力。網路／browser／Windows 未實測要記錄限制，不能以 Linux unit test 宣稱真實 provider／平台已驗證。

## 續做與驗證不足處理

從 checklist 選一項 runnable task；D1–D3 已由使用者定案，Task 1 從契約核對與基線開始，不重新等待決策。每項完成只記實際業務案例與命令結果，不維護 advisory 狀態。既有測試失敗先保留並分類，不能改期望值掩蓋不相容。

如果沒有 browser／網路，可用 fake transport／純 draft 測試完成自動化證據，但 manual business check 標為未驗證，交付摘要要明示。真實 live provider probes 保持 opt-in；不為了這次計畫新增全平台或所有欄位的測試矩陣。
