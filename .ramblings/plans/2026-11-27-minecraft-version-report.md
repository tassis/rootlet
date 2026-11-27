# Build-time Minecraft Version Catalog Maintenance Plan

**Goal:** 發版時從 Minecraft／Fabric／NeoForge／Forge 官方來源自動取得最新版本清單，產生單一 JSON catalog 並於編譯時嵌入交付用 binary。
**Current Risk:** 中；上游版本格式可能改變，來源可能暫時失敗；必須區分已發布版本、符合 Rootlet 現有 adapter 的候選版本與真正支援的安裝流程。
**Approach:** 增加獨立的開發／CD 用 catalog generator，重用既有 provider metadata transport。使用 JSON 作為 generator 與編譯之間的資料契約，沿用 `go:embed` 將產生的檔案嵌入 binary。發版工作只查詢一次，各平台共用同一份快照；一般開發建置仍可使用 repository 內的預設 catalog。
**Verification Strategy:** 官方 metadata schema 核對、固定 JSON/XML fixtures 驗版本分組／排序、生成檔驗證、Wizard catalog 讀取與離線測試、同一快照的實際 binary 建置及 API smoke test。
**Parent Mission:** None；既有 product-foundation mission 維持 paused。
**Parent Phase:** N/A；獨立版本資料生成及發版注入機制。

---

**Execution State:** `.ramblings/checklists/2026-11-27-minecraft-version-report.yaml`
**Baseline:** `61d22a2d9a353dec58e0cfd6ea755e0d5cb95ee7`，Go 1.27.4。除本 plan/checklist 外無既有修改。
**Execution Gate:** 使用者已明確要求開始實作；不得自動提交／發版。

## 選定架構

```text
Mojang / Fabric / NeoForge / Forge
              ↓
      catalog generator
        catalog-data.json
              ↓
        validation + go:embed
              ↓
       Rootlet release binaries
```

- 現有 `internal/provider/minecraft/wizard.go` 已嵌入 `catalog-data.json`；優先沿用編譯時產生檔案的方式，不將大型 JSON 塞進 linker flags，也不要求使用者另放 catalog 檔案。
- Repository 內保留可建置的預設快照。CD 在隔離 checkout／build workspace 內以驗證過的新快照替換 embed 輸入；不必為每次上游版本變動做一次人工 commit。
- Catalog 包含 schema version、UTC 取得時間、固定官方來源、Minecraft 正式版本（含 declared latest）、各遊戲版本對應的 Loader exact versions。保留完整發布清單，正式版及預覽版分開；預設建議選每個遊戲版本的最新正式 Loader。
- 自動曝光版本、原有管理模式的 adapter 相容性及實際安裝能力分開。維護相容性規則（支援的 Minecraft／Loader 命名、必要 launch family）由程式控制，不能由下載的資料解除。新資料若符合既有規則可自動進入候選版本選單；尚無法映射的上游版本保留在 JSON 的診斷資訊中，不列入可選版本。文件不把 metadata 查詢成功當作已通過 installer／launch 測試。
- 舊 catalog 內已維護的精確版本仍可選；更新不能因只保留 latest 而移除既有相容版本。既有 Instance 的版本、locked artifact、匯入宣告及使用者已選的版本維持原樣。
- Runtime 版本選單以 binary 內嵌快照為基準，啟動後查看版本清單不必依賴 live catalog API。既有 Mojang 查詢邏輯供 generator／必要 metadata resolution 重用；真正 Prepare/Start 所需的 artifact metadata、checksum 驗證和下載仍按原本流程處理。Catalog freshness 以快照資料的時間及來源為準，不將編譯時資料冒稱 live response。

## 預計操作入口

```sh
make versions
make release-catalog
make build
```

- `make versions`：將格式化的最新 JSON catalog 輸出到 stdout，不改 embed 檔案。
- `make release-catalog`：執行 generator，將單一 JSON 寫入 release staging，驗證通過後才將 JSON 放入 `internal/provider/minecraft/catalog-data.json`。以隔離 build workspace 執行；普通 `make build` 不會自動連外更新。單機發版用 `make release-build` 依序生成、驗證、建置；matrix 各 job 使用已傳遞的同一 JSON，再執行 `make validate-catalog`、建置。
- CD：先執行一次 `make release-catalog`，保留 catalog 及 SHA-256，再執行 frontend build 和各目標平台的 Go build。各 matrix job 必須使用同一份 catalog artifact，不獨立抓取。JSON 本身包含版本及來源資訊，無須另產生 TXT。
- 目前 repo 尚無 CD workflow；本計畫交付可直接供 CD 呼叫的生成／驗證／build 入口與流程文件，並以本機隔離 release rehearsal 驗證。真正的 tag 觸發、自動發佈 workflow 依發版政策另接線。
- 上游有必需來源失敗時，輸出可辨識的部分診斷、非零退出，禁止將不完整 JSON 當新 catalog 注入。已有有效預設檔可用於一般開發；發版不得不知情地降級成舊清單。

## Task 1：官方 metadata 與版本對應

**Files:** Read `internal/provider/minecraft/{catalog-data.json,wizard.go,provider.go}`、`internal/provider/minecraft/managed/{mojang,fabric,neoforge,forge,http,policy}.go`。

- Mojang：沿用 `Mojang.ReleaseCatalog`、官方 manifest 的 `latest.release` 與正式版清單。
- Fabric：核對 `https://meta.fabricmc.net/v2/versions/loader/<minecraft>` 的 stable、版本及相容性；評估官方全量 game/loader metadata 能否可靠減少請求，不假設所有 Loader 均適用所有遊戲版本。Loader 與 Installer 的版本分開。
- NeoForge：官方 Maven `net/neoforged/neoforge/maven-metadata.xml`，另處理 1.20.1 的 `net/neoforged/forge` 歷史命名；核對新版遊戲／Loader mapping，未知規則標 unmapped。
- Forge：官方 Maven `net/minecraftforge/forge/maven-metadata.xml`，以 exact Minecraft prefix 分組，保留完整 coordinate；latest 與 recommended 不混用。
- 查詢範圍包含全部正式 Minecraft 列表；Loader mapping 只查有官方相容 metadata 且落在明確 adapter 範圍內的遊戲版本。保留目前 catalog 版本及最新正式 Minecraft 的查詢結果。Maven metadata 每來源取得一次；Fabric 批次或有界併發／總 deadline，依官方資料實際形狀決定，不逐一重複查所有歷史版本。
- 記錄官方資料大小、Content-Type、預覽版標記、具代表性的 JSON/XML fixture；沿用既有 HTTPS/allowlist/redirect/metadata 限制。必要的來源專用大小限制須由實際資料支持。

**Completion:** 四個來源與映射有官方證據，明確列出新命名需增加的相容性規則。

**Execution clarification:** 實測 Mojang 最新正式版26.3；Forge/NeoForge 舊 adapter 僅接受1.x形式，不自動擴張新版規則。Maven 無逐版 stable flag，無 qualifier 的數值版本僅標為正式候選，不假稱官方推薦。Fabric 使用官方 stable 與 positive Java minimum。各 metadata 已核對低於2MiB；Forge 一次 fetch403，另一次正常GET成功，generator仍須依既有transport fail closed。

## Task 2：Catalog generator 與共用資料契約

**Files:** Create `internal/provider/minecraft/managed/version_report.go` and `version_report_test.go`（共用資料契約、收集及 validate，避免第二份 catalog model）；Create `cmd/version-report/main.go` and `main_test.go`。必要時從既有 provider 檔案小幅抽出可重用映射 parser。

- generator 以 exact version 去重、數字及官方語意排序、正式／預覽分組，輸出穩定排序且縮排的 JSON（只有時間等明確 provenance 欄可隨查詢變動）。同一份 JSON 包含 latest、目前及新增候選、unmapped 與各來源狀態；失敗診斷輸出至 stderr，避免產生可被誤用的不完整 catalog。
- 設計與 `catalog-data.json` 既有 `minecraft/platforms` 對應相容、可明確驗證 schema 的資料。檢查必要來源完成、latest 存在、重複與空值、Loader 映射、合法版本字串；失敗資料不得覆蓋有效輸入。產生完整檔後再更新 embed 輸入，避免半寫入。
- `go run ./cmd/version-report` 將格式化 JSON 輸出至 stdout，可搭配 repeatable `--minecraft` 作為開發者調查入口；完整 release 生成模式不接受部分查詢結果冒充完整 catalog。
- Tests：正式/preview、數值排序、unknown naming、NeoForge 1.20.1、Forge exact prefix、來源錯誤/取消/重複取得、部分／錯誤 JSON 不可注入，以及同一 fixtures 產生相同快照內容。

**Verification:** `go test ./cmd/version-report ./internal/provider/minecraft/... -count=1`。
**Completion:** 能從同一次取得的資料產生單一合格且易讀的 JSON，失敗有非零退出且有效檔案保留。

## Task 3：Binary catalog 注入與 Runtime 消費

**Files:** Modify `internal/provider/minecraft/{catalog-data.json,wizard.go,provider.go}`、`internal/provider/minecraft/{config_test,provider_test}.go`、`Makefile`；更新 provider 正確相容性所必須的 adapter 規則及對應 tests（由 Task1 證據決定，不猜測）。

- Wizard 讀取 validated embedded catalog，不再以 live Mojang list 成功作為顯示已知版本的必要條件。沿用現有 options/recommendation/draft 契約，明確處理編譯快照資訊；舊版本輸入或已儲存精確值不被最新建議取代。
- Fabric/NeoForge/Forge 均使用每遊戲版本的列表；Forge 保留既有 exact version 輸入契約，是否調成 select 先核對現有相容性與 UI 傳遞，不因版本清單更新而排除原先合法手輸版本。
- 將資料取得與 build 分開：`make release-catalog` 生成並驗證 JSON embed 輸入；`make build` 維持 frontend→Go 的建置順序。CD matrix 下載同一份 JSON 至固定 embed path 後驗 SHA-256 與完整性。生成步驟只需一個明確命令；不在一般測試或建置時隱式上網。
- 使用固定的候選 catalog fixture 建置 binary，驗 `/api/v1/onboarding/describe` 確實出現 fixture 版本，不因外部 metadata 不可用而消失；檢查所有四個平台、錯誤 catalog 拒絕和既有精確 draft 值保留。若需調整 UI 呈現，先更新計畫與 Svelte workflow，再以既有瀏覽器案例驗回歸。

**Verification:** `go test ./internal/provider/minecraft/... ./internal/app ./internal/httpapi ./internal/integration -count=1`；既有 onboarding/unit tests 與 isolated binary API smoke。
**Completion:** 不依賴 runtime live list 的版本清單能由 CD 外部生成檔確實進入 binary，且唯一執行檔即可讀取。

**Execution clarification:** 移除已無 consumer 的 runtime Mojang catalog cache；Wizard 直接解析一次內嵌快照。歷史預設 catalog 缺最新取得 provenance，明確標成 stale。Fabric stable=false 並不等於一定是預覽版：實際舊版0.16.9仍存在於相容清單但旗標已改；`previews` 包括非推薦舊版，保留精確選項，不自動推薦。Forge qualified coordinate 因舊 adapter 不接受而放入 unmapped。最終驗證使用 `internal/cli/catalog_unix_test.go`，比對 API catalog revision 與實際 JSON SHA256，不依賴檔名來認定 embed 成功。

## Task 4：實際 release rehearsal

**Files:** Review generator、catalog 與 `Makefile`；新增 `docs/development/version-catalog.md`（CD 入口、artifact 傳遞、失敗與重現方式）；更新 checklist。短 README 保持原本使用者取向。

- 在隔離 build workspace 以 `make release-catalog` 一次實際取得官方 catalog，檢視 JSON 的來源、版本、hash 與 support/mapping 差異；網路不可用時保留明確阻擋，不能以 fixture 當實際發版資料。
- `make test`、`go vet ./...`、`make build`；同一快照再做 linux/amd64、windows/amd64、darwin/arm64 的 compile smoke，確認 embed 輸入一致。非本機平台標 compile-only。
- 在隔離 binary/root 驗各平台版本清單、最新建議值；重跑 onboarding/import browser suites 驗建立與匯入不退化。真正的新版本 installer／launch 支援須依實際測試證據確認，metadata-only 報告不算啟動驗收。
- 記錄發版快照 SHA-256、生成時間與各 binary 建置來源；重驗失敗生成不覆寫舊檔。`git diff --check`、清理測試資源；不自動 commit、push 或發佈 release。

**Completion:** 可將同一份實際查詢的 JSON catalog 注入所有發版 binary、正常顯示版本。後續接 CD 只需呼叫已驗證入口並傳遞單一快照 artifact。

## Resume

從同名 checklist 第一個待辦 task 開始。版本資料生成、相容性規則與 release artifact 共用是本計畫的執行契約。

## Commit 前的生成檔整理

使用者要求考慮忽略自動擷取的 JSON。保留單一生成檔 `catalog-data.json` 並加入 Git ignore；將原本的小型歷史快照保留為 tracked `catalog-default.json`。`go:embed` 透過固定 pattern 包含預設快照與存在時的生成檔；有生成檔優先使用，無檔才使用預設。生成檔無效不能靜默降級。Release 生成及驗證必須確認預設的既有精確版本仍在清單。本機已擷取的 JSON 保留於原路徑，乾淨 checkout 不需網路即可建置。
