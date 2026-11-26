# Game-neutral Core and Wizard Maintenance Plan

**Goal:** 讓核心只處理共用文件、儲存與生命週期；由 kind 選定的 provider 擁有遊戲設定、驗證、wizard 資料與遊戲能力，前端保留適配介面。
**Current Risk:** 高。Minecraft 仍滲入 packfile、server 模型、本機 JSON 驗證、lifecycle 快照及 HTTP／前端；只搬解析器會留下未驗證 payload、雙重規則與不相容文件。遊戲測試也仍透過 lifecycle 私有欄位耦合實作。
**Approach:** 按已確認的格式與編輯邊界，加法式建立無循環的 provider codec／wizard 資料接縫，先移走 lifecycle 的遊戲測試，再以一個 backend checkpoint 同步切換模型、packfile、儲存與 lifecycle。之後接通用 API 和前端，最後刪除舊模型。測試不因遷移而公開內部欄位；每個完成切片可編譯，但格式／API 與內嵌 UI 必須同批完成才視為可交付。
**Verification Strategy:** 僅新增／調整業務與操作安全測試：解碼合法性、初始化權威、immutable identity、參數完整性與合法性、平台重建草稿、cache 失敗與啟停結果。保留既有有價值的回歸案例，合併重複測試；格式／依賴用編譯與靜態檢查，不另寫結構測試。最後執行 make test 與受影響套件 race tests。

---

**Execution State:** `.ramblings/checklists/2026-11-25-game-neutral-core.yaml`
**Planning Input:** `.ramblings/briefs/2026-11-25-game-neutral-core.md`

**Current Contract — 2026-11-26:** 建立不等於 setup；未使用的已建立實例仍可改身份。選擇不清空或詢問 discard；Managed/Hook setup 開始後（失敗亦同）、external 首次實際執行後才固定身份。Tasks 1–10 是較早切片的歷史，若與此段或 Tasks 11–13 不同，以本段與最新使用者決議為準。

**Game/Deployment Contract — Task 14:** 先選遊戲，部署方式是該遊戲下的獨立選項；基本 script/executable，Minecraft 增加 managed/JAR。方法不能改遊戲，只變更下方適用欄位。Minecraft 的非 managed wrapper 可使用外部 script/exec，不等於切換成 generic game。

## 範圍與既有工作

- 這是新的語意／資料契約切換，不重開已完成的 backend-boundaries checklist，也不把該計畫的測試當成本計畫的完成證據。
- Product Foundation mission 保持 paused，Instance Declaration Cutover 的 deferred 工作不因此恢復或結案。
- 執行進度以 checklist 為準，規劃內容本身不代表完成證據。不做 commit、push 或 publication。
- Rootlet 仍管理一個 root／一個 owned server process，維持單一 Go binary 與靜態 SPA。
- 不提供 reset、清理、已使用實例的遊戲／平台更換、world 轉換、檔案遷移；未使用組態可以修改但不清理 root 檔案。使用者自行刪檔；缺少本機權威時才可走首次初始化。已有但損毀或不支援版本的文件不能被當成不存在。
- 不重設計現有 onboarding 完成後的導航與提示；本計畫只替換資料來源、選項與提交契約。
- 前端可有 Minecraft 適配頁面／group；後端 provider 以外不得再判斷 Minecraft、Fabric、Forge 等具體遊戲資訊。
- Java、script、exec、OS process groups／Jobs 屬於執行技術，不是遊戲。保留有用途的 runtime 與共用 typed process spec，不因去 Minecraft 耦合把它們全改成 map。

## 已確認的決策

使用者已確認下列決策，不再以格式升版、日常編輯或步驟政策作實作阻擋。Task 1 仍須記錄當前基線，不因決策定案而視為已完成。

| 決策 | 已定案 | 保留界線 |
| --- | --- | --- |
| D1：格式及相容性 | 尚未 release，直接修改開發期格式，沿用 `schema_version = 1` 與本機 `formatVersion = 2`，不升版、不做舊形狀相容／遷移或雙寫。Local shape 按 common/config/providerState 分離實作，不需另加升版流程。 | 舊形狀若不符合新 validator，回欄位／格式診斷並保留 bytes；不能因版本號仍相同就接受、默默改寫、刪檔或回退。新輸出只使用 kind 同名 table。 |
| D2：建立與 setup 分離 | 2026-11-26 更新：未執行 setup/execution 時可修改全部身份選擇；Managed/Hook setup 開始後或 external 首次實際執行後固定身份。日常名稱、heap、argv、runtime 仍可離線修改。 | 使用後不能解鎖、清理或轉換 world。未使用重新設定由後端驗證新 provider/input、CAS 寫入，client 不寫 providerState／identityLocked。 |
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
| `PUT /api/v1/instance/draft` | 更新已有且未使用的 Instance，接 draft 與 revision，重驗 provider 及 setup inputs；不是第二次 bootstrap，不安裝或刪檔。 |
| `GET/PUT /api/v1/instance/provider` | 目前實例的公開 provider 設定視圖及已允許的日常設定更新；PUT 需其設定 revision，不接受內部 providerState。 |
| `POST /api/v1/instance/actions` | 目前 provider 公開允許的具名 action，例如接受 EULA；provider 檢查 action 與具體 payload，不是任意 method RPC，也不接受任意下載 URL 或 executable。 |

Start／Stop／Prepare／logs／runtime 保留通用用途；Java API 是 runtime 能力，無需為了沒有遊戲 URL 而再改名。移除 `/api/v1/minecraft/versions`、`/api/v1/setup/eula` 與舊遊戲 settings 接線；provider 內部可保有 Minecraft 命名函式，HTTP 核心不可 import Minecraft 實作或錯誤型別。

- `describe` 是查詢：可讀取／快取 catalog 與必要 root 偵測，不採用、不安裝、不跑 hook、不接受 EULA、不啟動。只回傳資料，不回傳可執行 UI 程式碼、任意元件路徑或 workflow 腳本。
- Describe 先判斷資料依賴；缺少取得相依 options 所需參數時，不發該 catalog 請求，回傳需要的參數資訊。Unavailable 以可重試狀態／診斷呈現，不偽裝成空 options 或已選值無效；submit 所需信任 snapshot 不可用則可重試失敗且零寫入。
- 前端保存 draft 並管理畫面流程。Describe 接受任意填寫順序的部分資料，正常未填完回 200 加 missingParameters／diagnostics 和 canSubmit=false；不因順序回 409，不設 blocked steps 或後端頁面歷史。409 保留給已初始化、revision 衝突等實際業務衝突。
- guided submit 忽略 client 的「完成」旗標，重驗完整草稿、provider payload、目前 root 與 local authority。已初始化一律拒絕再次 bootstrap。
- 前端適配元件可以依 kind／group 呈現，但版本相容性、選項與預設值只由 provider 提供。欄位種類限當前需要的 text/select/number/boolean/argv 等，不先做任意 schema renderer。
- 未使用的草稿／已建立 Instance 改平台或 kind 時，保留共同輸入及各選擇的適用欄位；只讓舊查詢結果失效，不清空整份表單、不問 discard。已使用後才不提供身份切換入口，沒有 reset API。
- 身份選擇變更使 query generation 前進而不重建整個 DOM。提交開始後凍結切換；成功不能被忽略，失去回應須重讀並比對明確提交的參數及 revision，不能把其他客戶端的不同組態當成本次儲存成功。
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

### 2026-11-26 決策更新：建立不是 setup（取代前述建立後固定身份／切換整份清空規則）

使用者確認：建立與 setup 是不同操作。草稿和已建立但未使用的實例都可修改 kind/platform/版本/啟動方式，不清空共同輸入，不因預設或互動紀錄提示 discard。Managed/Hook setup 一旦開始即固定身份，失敗仍固定，只可重試原設定；外部 executable/script/JAR 在首次實際啟動前可改，之後固定。執行中不可修改；日常名稱、heap、argv、runtime 更新保持可用。無 reset/cleanup/world conversion。

### Task 11：持久化使用邊界與 setup 前重新設定

**Files:** `internal/server/model.go`、`internal/store/serverstate/{store,portable}.go`、`internal/serverconfig/service.go`、`internal/lifecycle/{configuration,manager,instance}.go`、`internal/process/execution.go`、HTTP config projection/update 與對應 store/integration/app 業務 tests。
**Steps:** 新增 server-owned identity-use marker 與唯讀公開政策狀態。未使用時以同一鎖／revision、codec 與 verified input 流程重新建立本機設定，不能使用 client providerState。普通 Save 不成為解鎖捷徑；setup/已開始的 artifact/hook 記錄不可被回退。Managed/Hook 在執行前持久化鎖；external 在首次執行邊界持久化鎖，保留確定未執行時失敗的可編輯性與未知結果保守鎖定。HTTP 不再一律拒絕未使用 config/kind 改動。
**Verification:** `go test ./...`；業務案例：建立後換 kind/platform/process 成功、revision 競爭不覆寫、setup 失敗後拒絕身份變更但 runtime 可改、external 準備 no-op 不鎖／首次真正啟動後重啟仍鎖、客戶端不能清 marker 或注入私有 state、損毀文件不回退。

### Task 12：保留輸入並編輯已建立未 setup 的實例

**Files:** `web/src/lib/{onboarding-draft.js,rootlet.ts,api/rootlet.ts}`、`web/src/lib/components/{InstanceOnboarding,InstanceConfiguration}.svelte`、相關前端業務 tests。
**Steps:** 取消 reset/discard 判斷；選擇改變只替換選中 provider/process 所需形狀，保留共同輸入與 raw argv，不把非作用中 provider config 寫到新 kind。使 identity-change generation 只隔離舊查詢，不刪除表單。以後端 marker 決定已建立實例是否可編輯，載入現值後用 revision 更新而非再次 bootstrap；鎖定後只允許日常欄位。保留 Task 10 的穩定 DOM、當前驗證資格、凍結提交與結果恢復。
**Verification:** `npm test`／`npm run check`／`npm run build`、changed Svelte autofixer；真實 browser 空白表單切換 script/exec 無 confirm、帶文字換平台不清空、建立後未 setup 再修改並保存；setup/Start 後前後端一致鎖身份。

### Task 13：整體驗證與契約文件同步

**Files:** README、本 brief/plan/checklist 中被取代的鎖定規則與實際驗證紀錄。
**Verification:** `make test`、相關 race tests、`go vet ./...`、實際 binary/browser 建立→修改→setup/首次 Start 矩陣；不得把 deployment.ready（尤其 external no-op）誤當作已使用，也不以過去 Task 7/9/10 的完成紀錄替代新證據。不 commit 或改寫既有歷史。

### Task 14：遊戲先選，部署方式獨立（2026-11-26 使用者修正）

**Contract:** Create Instance 先選遊戲，再選部署方式。基本部署方式為 Script／Executable；Minecraft 額外提供 Managed／JAR。部署方式只切換下方欄位與 process/setup 形狀，絕不反向改動 game kind；只有遊戲選單可改遊戲。保留共同輸入、查詢隔離及先前使用鎖定邊界。選 Minecraft 的外部 script/exec 仍保有 Minecraft 設定／EULA／console 能力，不偽裝成 generic game；只有 managed 安裝必須使用直接 Java process。
**Files:** `web/src/lib/components/InstanceOnboarding.svelte`、`web/src/lib/onboarding-draft.js`、`internal/provider/minecraft/{config,wizard}.go`、provider/app/frontend business tests 及 browser case、README/brief/checklist。
**Steps:** 移除部署選擇推導 game 的邏輯與全域四卡片；未選遊戲不送無效 describe，先提示選遊戲。根據已選遊戲顯示允許的部署方式，下方只顯示目前 process 的欄位。Minecraft codec 接受外部 script/exec、仍拒絕 managed 非 Java；wizard 不對非 Java 回傳直接 Java runtime/heap/JVM 欄位。不要加 backend wizard 頁面順序或第二份版本相容性真相。
**Verification:** 真實 browser 驗未選 game、generic 的兩方式、Minecraft 的四方式逐一切換 game 不變／欄位對應／輸入保留，Minecraft 外部方式可實際保存再重新載入。Go 用 fake catalog/offline temporary root 驗 direct JAR + script/exec 合法、managed 非 Java 拒絕、EULA 規則仍有效且外部 process 不需要 Java inventory。`npm test/check/build`、Svelte autofixer、`go test ./...`、`make test`。

### Task 15：可見的驗證訊息與 Managed 建議預設值

**Contract:** 不需捲到表單最下方才看到驗證結果；摘要置於表單上方且可跳到問題，詳細訊息靠近對應欄位／群組。Managed 新建採用 provider 的建議值（名稱、platform、目前可用的穩定精確版本、適用 loader、heap、args、runtime），不讓前端擁有第二份版本相容性。只填空白且未碰過的值；使用者已輸入、刻意清空、已儲存值與既有精確版本不可被後續回覆覆蓋。讀查／預設填入不建立、不 setup、不 Start。
**後續已接受的選項精簡：** Minecraft 正常新建僅提供 Managed／JAR／Script；Executable 留給 Generic／其他遊戲。保留底層外部執行能力與已載入的宣告，不因隱藏一張新建卡片而改寫現有設定；部署方式仍不得反向改遊戲。此項取代 Task 14 的 Minecraft 四卡片要求。
**建議值細節：** 自動建議值可隨使用者明確修改 platform/version 依賴而重新計算；已由使用者選定的精確值仍保留。Loader 的明確修改／清空按 game+platform 記住，不能把 Fabric 的 touched 狀態錯套到首次選 NeoForge；背景更新不清非空版本。摘要在捲動區之外固定顯示，不能用覆蓋表單控制項的 sticky 區塊擋住操作。
**Files:** `web/src/lib/components/InstanceOnboarding.svelte`、`web/src/lib/onboarding-draft.js`、`internal/provider/minecraft/wizard.go`、provider/frontend/browser 業務 tests、README/checklist。
**Verification:** fake catalog 驗 default 來自同次 provider options、無目錄時不杜撰版本；前端驗只填 untouched 空白、跨 family args 清空不被 nogui 覆蓋、舊回覆不改目前草稿。真實 browser 驗頂部摘要與 Script 群組錯誤可見、點擊導向目標；Managed 選擇後推薦值自動就緒且實際可儲存，改值後目錄／其他欄位更新不覆蓋。`npm test/check/build`、Svelte autofixer、`go test ./...`、`make test`。

### Task 16：精簡部署選擇與穩定表單幾何

**Contract:** Managed/JAR/Script 縮成並排選擇按鈕，長說明改成共用選取說明，不以大卡片迫使使用者捲動。輸入框／select 固定高度，欄位靠上對齊；驗證訊息出現／消失不拉伸鄰欄或推動下方欄位。保留固定高度回饋空間，長訊息可由頂部摘要完整閱讀／跳到問題。使用者另要求移除 `Use provider-suggested arguments` 按鈕；保留 Managed 初始安全預設，但沒有一鍵覆寫入口。
**最新使用者修正：** Create Instance 不選 Java runtime，新建使用 Auto，不為建立表單掃描 inventory；runtime 仍可在建立後的 Instance settings 調整。已儲存草稿的 runtime 不可因隱藏新建欄位而被覆寫；Edit Instance 保留既有 runtime 編輯能力。
**Files:** `web/src/lib/components/InstanceOnboarding.svelte`、`web/test/onboarding-browser.test.js`、README、checklist。
**Verification:** 真實 DOM 比較 desktop/narrow 三按鈕同列及緊湊高度；初次填寫欄位可見；驗證前後控制項高度、寬度及相對座標不變，鄰欄不跟著長大，錯誤仍可讀及導向。驗證覆寫按鈕不存在且自訂參數保留。Svelte autofixer、`npm test/check/build`、`make test`。不改 provider/default/identity 政策、不 commit。

### Task 17：依部署方式呈現 Java 選擇並共用 runtime 管理視窗

**Contract:** 取代 Task16 對所有新建 Java 一律隱藏選擇的規則。Managed 新建不顯示 Java 推薦／最低版本／runtime 控制，由 Rootlet Auto 管理，建立後仍可改。JAR 在原本 Java major 欄位位置改為 runtime 下拉選單，右側按鈕開啟同一個 runtime library modal，不離開或重建草稿。掃描與安裝後更新可選 runtime，不默默更換選擇。新建 JAR 切到 Managed 使用 Auto，返回 JAR 保留明確選擇。既有設定的 runtime 與 minimumVersion 均保留；minimumVersion 是可選相容性提示，不從所選 runtime major 假造，後續 editor 不能強迫原本未指定的提示。
**Files:** `web/src/lib/components/{InstanceOnboarding,InstanceConfiguration,JavaRuntimeLibrary}.svelte`、`web/src/routes/settings/+page.svelte`、`web/test/onboarding-browser.test.js`、README/checklist。
**後續使用者確認：** 編輯頁亦移除最低 Java major 的手動輸入與對該輸入的前端驗證／readonly 接線，只保留 runtime 選擇；既有 minimumVersion 資料及 provider 內部需求不刪除、不轉換，runtime／heap 更新仍原樣 round-trip。可保留唯讀版本資訊，不再讓使用者同時維護兩份 Java 選擇。
**Steps:** 抽出 Settings 現有 inventory/catalog/verified install dialog，保留 directory 設定及安裝期間的 busy/close 保護；以 typed callbacks 發布 inventory、install/busy 狀態，非導航或全域草稿重設。JAR 支援 Auto、有效 inventory ID 與既有缺失 ID 的保留顯示；Managed 建立不掃 inventory，existing editor 仍可使用。
**Verification:** 每個 changed Svelte autofixer，`npm test/check/build`、`make test`；真實 embedded binary/browser 驗 Managed 無 Java 控制、JAR 同列 select/manage、開關/Escape/窄畫面不丟草稿或焦點、不隱含建立；真實 scan 更新及錯誤重試。用明確標示的 browser transport fixtures 驗 install 完成後 inventory 更新、pending 不可關閉、失敗可重試；不以 fixture 宣稱下載／Java 執行。驗 Settings 共用 modal、existing minimumVersion/runtime 保留，以及既有 create/edit/identity 鎖定回歸。不 commit。

### Task 18：釐清伺服器 JAR 欄位命名

**Scope:** 使用者確認將 Create 的 `JAR path` 改為 `Server JAR`，加上 `server.jar` placeholder，與右側 Java runtime 選單及既有編輯頁命名一致。只改呈現與對應 browser locators，不更改路徑值、預設值、驗證或執行政策。
**Verification:** changed Svelte autofixer、`npm test`、`npm run check`、`npm run build`、`git diff --check`；這次純文案修改不以先前 browser 紀錄宣稱重跑實測。

### Task 19：新建 JAR 預填 server.jar

**Scope:** 使用者要求將 Task18 的範例改成實際初始值；新建 JAR 草稿預填 `server.jar`，不是每次驗證自動補空白。保留使用者修改、刻意清空、方法切換記憶和既有設定；不改 Managed 輸出、檔案或 runtime 政策。
**Files / verification:** `web/src/lib/onboarding-draft.js`、draft business tests 及 browser default-value assertion；`npm test`、`npm run check`、`npm run build`、`git diff --check`。單元案例驗初始值與平台／方式變更後保留自訂及空白路徑。不以預填值宣稱檔案存在或已執行。

### Task 20：匯入參數先進 Create Instance 檢查再建立

**Contract:** root instance.toml／上傳或貼上 TOML 的 UI import 只解析成未儲存草稿，帶入同一個 Create Instance 表單供檢查修改；按 Create 才建立 authority，取消、讀查、驗證不 setup／Start／改宣告。既有 authority（含損毀）不可被預覽或再次 import 覆蓋。完整保留 canonical provider config、明確空值／argv／heap、minimumVersion、已正規化 stop、Hook 與 Java argfile／bundled installer，不套新建的建議值。只有使用者明確換部署方式才替換該 process contract。
**Backend:** Portable 提供非變更性的 import preview，沿用 packfile/provider codec。root preview 提供 manifest revision；Create 的來源明確為 root 或 upload 並帶編輯後 draft，root 需 expected revision，沿用 store→manifest 鎖序並在採用前後檢查來源。最終仍重新驗 provider/envelope/runtime 與 setup inputs，不接受 private local/providerState。保留既有程式用 raw root/upload bootstrap，UI 不再直接呼叫它。匯入宣告沿用 codec 合法性而非強制目前 catalog 可用；describe 的 declaration 驗證模式與 final imported-draft 提交均由同一 codec/envelope 驗證，普通新建仍使用原本 provider catalog 規則。無後端 wizard 步驟、session/token 或 migration。
**Frontend:** import dialog 讀查成功後經 typed callback/context 開同一 wizard；root detected import 可直接切入。匯入旗標阻止 suggestions／dependent automatic clears，完整 clone canonical definition 而非前端重建 TOML。顯示 imported Hook／argfile／installer 值；欄位與 raw argv 保留、晚回覆隔離、提交凍結和 authority recovery 不退回。
**驗證路徑補充：** provider 可透過 DeclarationWizard 提供無 catalog 查詢的宣告編輯欄位，Minecraft 使用該路徑；HTTP 仍以同一 codec/envelope/runtime diagnostics 決定宣告合法性。UI 先檢查再建立，不代表 API 要保存或驗證 wizard 導航歷史；原本 raw root/upload 明確 bootstrap 仍是合法首次建立 API，不提供 reimport。
**Files:** `internal/store/serverstate/portable.go`、`internal/httpapi/{instance,onboarding}.go`、app/store 業務 tests；`web/src/lib/{api/rootlet.ts,rootlet.ts,onboarding-draft.js}`、`components/{InstanceOnboarding,InstanceManifestDialog,InstanceConfiguration}.svelte`、layout/Instance route、frontend/browser tests、README/checklist。
**Verification:** preview 無 authority／setup 寫入、invalid/symlink/missing/existing/damaged guard；root revision change/remove 與採用期間改動拒絕且不覆寫、upload detached snapshot；Hook／argfile／bundled installer／provider config／omitted-stop 正規化與 private state 拒絕；catalog 離線仍可檢查與建立合法匯入宣告。真實 browser 驗 root 與 upload import→已帶值 Create→修改→明確 Create，取消未建立、預設不覆蓋、檔案不改、重送／已初始化拒絕；既有 create/runtime 管理回歸。每個 changed Svelte autofixer、npm test/check/build、go test ./...、相關 race、make test、git diff --check。不 commit。

### Task 21：後端無行為變更的責任收斂與 handler structs

**Contract:** 基於已提交 ac2ad78 做整理，不改 routes／順序、DTO／JSON／OpenAPI schema、status/message、預設值、格式、採用／身份／revision／setup/execution 行為。使用者允許評估 handler struct；對 Instance、Onboarding、Java、Lifecycle、Provider 與 Rootlet settings 這類有共用依賴的 resource 用私有 struct methods，struct 只持有現有依賴、不持有 request state、不新增 service/interface/framework。Health、middleware、sanitizer、schema/error 等純函式不硬套 struct。
**HTTP slice:** instance.go 留 resource registration 與 request methods；拆出 instance_types.go、instance_views.go、instance_openapi.go、instance_sanitize.go、instance_errors.go。Provider settings 與 application settings 分清，provider projection／runtime-update normalization 移到 provider_projection.go。維持型別名稱與既有 register 函式邊界；在 touched common HTTP 檔清掉將 lifecycle 稱為 minecraft、將 serverstate 稱為 instanceconfig 的舊 alias，不對無關 provider/tests 做全 repo 更名。
**Composition slice:** app 組裝改為少量具名、明確的 provider wiring helpers 與展開的 dependency literals；保留同一 codec/provider/wizard/cache/Java service 實例、註冊順序和錯誤處理，不引入動態 registry 或一行 wrappers。不改 serverconfig embedding 或 lifecycle.Manager 的鎖設計。
**File-read slice:** Store 與 Portable 的 opened-file 讀取／讀後 identity-size-mtime-path 檢查完全相同，可抽私有 primitive；保留兩個 caller 在 directory/missing/open/fstat 的不同錯誤 Operation/Cause，保留各自 locking context、handle close、權限、revision 及交易前後重驗。不是為減行數而合併獨立安全保證。
**Files:** internal/httpapi 各 resource handler 與上述責任檔、internal/app/app.go 與具名 provider 組裝檔、internal/store/serverstate/{store,portable,file_read}.go、本 plan/checklist。Frontend source 不改。
**Verification:** 已確認基線 ac2ad78 工作樹乾淨且 go test ./... 通過。改動前後比較完整 OpenAPI JSON fingerprint（同版本 binary、獨立空 root）；不改既有測試期望來掩蓋差異。每個 slice 跑相應 Go suites；最後 make test、go test -race ./internal/httpapi ./internal/app ./internal/store/serverstate ./internal/serverconfig ./internal/lifecycle ./internal/integration、go vet ./...、git diff --check，重建 embedded binary 跑現有 root/upload import 和 ordinary/Managed 四個 browser cases。驗 private projection、missing/symlink/race、CAS／identity boundary 與錯誤契約仍成立。必要新測試限安全／真實業務差異，不測純 struct mapping。不自動 commit/push、不改前一筆歷史或 paused mission。

### Task 22：依 resource 收回 DTO／views，避免過度拆檔

**使用者修正：** 取代 Task21 按技術類型拆開 Instance DTO/views 的安排。DTO、response mapping 和 resource 專用投影／sanitization 跟 handler 放同一檔；只有通用 helper／errors 可另外共用，OpenAPI 可獨立。保留 dependency-only handler structs、組裝與讀檔整理，不改 API／資料／錯誤或安全行為。
**Files:** 將 instance_types.go、instance_views.go 及 resource 專用 sanitizer 收回 instance.go；instance_openapi.go 保留；通用字串／參數／診斷 path sanitizer 放 sanitization.go，共用錯誤放 errors.go。Provider projection 同樣收回 provider.go；provider_settings.go 已含自己的 DTO／mapping／methods，不再分層拆檔。刪除多餘的 types/views/projection 檔，不新增 abstraction。
**Verification:** gofmt、go test ./...、相關 HTTP/app race、go vet ./...、git diff --check；重建 binary 比較 canonical OpenAPI 與既有634102c8027a98c7e0705904af6df9213b4ab4eb455b8e74f7c1918d65bad1d4、22 paths／68 schemas。純 Go 檔案分組不冒稱重跑前輪 browser 或前端檢查，不改既有測試期望，不 commit。

### Task 23：用 struct builder 收束 OpenAPI 建構 helpers

**使用者指示：** nonNullableSchema 等零散 schema helper 收進私有 struct builder，避免一堆 package-level functions。保留單一既有 configure 入口，在 instance_openapi.go 內由 lifecycleSchemaBuilder 持有當次 document 並以 methods 統一 build/reference/discriminator/nullable/object/property 選取；不新增細分類型檔案、exported API、interface 或通用 fluent framework。
**Safety:** 每次 configure 建立獨立 builder，不共用可變 request/global 狀態。nonNullable 仍淺複製 schema 後改 Nullable；variant/property 選取仍建立自己的 map，保留原有 child-schema reference sharing，不改來源 properties。維持 OneOf/AnyOf/required/nullable/AdditionalProperties、reference、draft 注入與 PrecomputeMessages 順序／產出。
**Verification:** gofmt、go test ./...、go test -race ./internal/httpapi ./internal/app、go vet ./...、git diff --check；重建 binary 確認完整 canonical OpenAPI SHA256 仍為634102c8027a98c7e0705904af6df9213b4ab4eb455b8e74f7c1918d65bad1d4（22 paths、68 schemas）。不改測試期望、frontend 或 endpoint 行為，不 commit。

### Task 10：修正初始化表單互動回歸（使用者回報）

**Scope:** 修正重構後 dropdown 導致欄位重建／文字遺失、無法完成建立的回歸；保留既有操作呈現與新 provider API，不另設計初始化流程。
**Files:** `web/src/lib/components/InstanceOnboarding.svelte`、`web/src/lib/onboarding-draft.js`、相關業務回歸測試及本 checklist。
**Steps:** 先以真實瀏覽器重現，分開穩定表單輸入、展示用 options 與當前草稿驗證有效性；一般版本／runtime／stop 選擇不清空文字，不將 lookup pending 當成移除欄位。檢查 dialog attachment 是否意外追蹤草稿。只有明確 kind/platform 身份變更才建立新草稿，不能把 launch method 或普通參數改動當成整份重置；恢復原本 launch-method 卡片互動。已提交凍結與過期回覆隔離不退回。
**Verification:** 重現前後對照；測試保留輸入、pending/失敗時 options 不消失但舊 canSubmit 不可用、argv 輸入不中斷、普通 dropdown 操作後可真正提交；瀏覽器從填表到本機 authority 建立，確認名稱／heap／argv／精確版本正確且沒有隱含 Start。`npm test`、`npm run check`、`npm run build`、每個 changed Svelte autofixer、`make test`。
**Completion:** 不能只以 controller unit tests 或一次空白表單建立宣稱修好，必須驗普通填表、焦點／DOM 穩定及真實提交。此項回歸不改既有 core/API 邊界、不自動 commit 或改寫 c847494。

從 checklist 選一項 runnable task；D1–D3 已由使用者定案，Task 1 從契約核對與基線開始，不重新等待決策。每項完成只記實際業務案例與命令結果，不維護 advisory 狀態。既有測試失敗先保留並分類，不能改期望值掩蓋不相容。

如果沒有 browser／網路，可用 fake transport／純 draft 測試完成自動化證據，但 manual business check 標為未驗證，交付摘要要明示。真實 live provider probes 保持 opt-in；不為了這次計畫新增全平台或所有欄位的測試矩陣。
