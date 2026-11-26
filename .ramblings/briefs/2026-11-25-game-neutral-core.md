# Game-neutral Core Brief

## Goal
provider 以外保持通用流程；所有特定遊戲的資料型別、解析、驗證、預設值與規則由該遊戲 provider 擁有。

## Context
前一份 backend-boundaries 重構已完成套件分層，但 `packfile/instance.go` 仍解析與驗證 Minecraft，`server.Definition` 仍有 MinecraftMetadata 等具體型別。使用者提出更嚴格的遊戲中立邊界；這是後續設計，不將前一份計畫的完成證據冒稱為此新目標已實作。

## Assumptions
Java 是執行環境而非遊戲，所以保留 runtime/java；TOML 是通用文件格式，所以 packfile 可理解格式但不理解 Minecraft 欄位。

## Scope
Provider 專屬設定、宣告解碼／編碼、遊戲 readiness、安裝來源與政策、啟動需求、正常關閉語意、properties／EULA／玩家資訊，以及特定遊戲 API 的型別與轉接。

## Non-goals
不做動態外掛框架或 registry；不把普通共用函式都改成介面；不建置任意 UI 腳本或通用 workflow engine。

## Constraints
按職責歸檔與合併，避免單行 wrapper。新增測試聚焦業務規則與直接影響操作／資料安全的結果。既有可攜宣告只在明確採用時成為本機設定，保留來源重驗、revision 與本機權威，不能在 Start 時重新讀可攜檔覆蓋本機狀態。

測試也遵守職責邊界：使用者明確指出 `fabric_live_test` 等遊戲專屬案例不應存在 lifecycle。Provider 規則／live probes 歸 provider；真實遊戲與 Manager 串接歸 integration；lifecycle 僅保留遊戲中立的通用業務案例與 fake provider。

## Chosen Direction
- **匯入流程後續決議：** UI 的 root／upload import 先解析並帶入同一個 Create Instance 檢查修改，按 Create 才建立，不因 import／取消而採用或執行。保留完整宣告參數、空值、Hook／argfile／installer 與 provider config，不套新建建議；root 帶來源 revision 防止檢查後換檔，uploaded snapshot 與原檔分離。宣告 codec 合法性不依賴目前版本目錄；API 仍可明確首次 bootstrap，不要求後端記錄 wizard 歷史，已存在／損毀 authority 一樣不可覆蓋。
- **新建選項與易用性後續決議：** Minecraft 的正常建立流程收斂為 Managed／JAR／Script；Executable 留在 Generic／其他遊戲，底層 external exec 能力不砍、不因隱藏卡片改寫已存宣告。驗證摘要留在捲動區上方且欄位附近有錯誤，Managed 新建可採 provider 建議預設；不得覆蓋使用者輸入、刻意清空或已存值。
- **遊戲／部署流程（2026-11-26 最新補充）：** Create Instance 先選遊戲，再選部署方式；基本為 script/executable，Minecraft 額外有 managed/JAR。部署選取只影響下方欄位與 process/setup，不能反向改 game kind。Minecraft 外部 script/exec 保持 Minecraft provider 的 EULA/console/config，不要求直接 Java；managed 安裝仍要求 Java。技術性的 generic-java 不作新建流程的獨立遊戲選項。
- **目前編輯邊界（2026-11-26，取代較早的儲存後鎖定／切換清空決議）：** 建立不是 setup。未執行 setup 的實例（包括已建立者）可改 kind/platform/版本/啟動方式；選擇不清空共同輸入、不問 discard。Managed/Hook setup 一開始就固定身份，失敗亦固定；external JAR/script/exec 第一次實際執行後固定。執行中不可編輯；之後日常名稱、heap、argv、runtime 仍可離線修改。無 reset/cleanup/world conversion。
- 使用者選定：不另加固定的 `[provider]` 包裝；以 `kind` 對應 root 下同名 table／dict，交給該 provider 解碼。例如 kind 是 `minecraft-java`，table 就是 `[minecraft-java]`。尚未 release，直接修改開發期格式，不做舊 `[minecraft]` 別名／舊 JSON 形狀相容或遷移；TOML schema 1 與 JSON format 2 保持原號碼。
- packfile 解碼通用 envelope（schema、kind、name、setup、process），保留同一份來源 bytes，將遊戲部分交給所選 provider 解碼與驗證。
- provider 不自行重開來源路徑。可保留完整 bytes 供 provider 重解析，或利用 TOML Primitive deferred decode；不以手工切字串抽表，也不讓 TOML 特定型別流入 lifecycle/runtime。
- server 的共用模型不再擁有 MinecraftMetadata、遊戲版本目錄、遊戲欄位定義或信任 allowlist。Provider 的具體設定轉成受控、經 codec 驗證的資料；不是讓不受驗證的 raw payload 直接流向執行層。
- lifecycle 只協調操作順序、互斥、進度與程序所有權。遊戲條件、runtime requirement 和 launch recipe 來自 provider，不出現特定遊戲判斷。
- 共用 httpapi 負責通用入口，request 的 kind／選擇值交由對應 provider 處理；不再以 Minecraft 命名 endpoint 承載其版本／wizard 能力。遊戲專屬資料、解碼與欄位描述政策由 provider 擁有，核心不因只改 URL 就視為已解耦。app 可明確組裝 Minecraft 實作，但不持有其業務規則。
- 匯出也經 provider 編碼；本機重新載入必須有對等的 provider 驗證入口，不能只完成 TOML import 的解耦。

## Alternatives Considered
- 只讓 packfile 保留 bytes，但繼續填入 server.MinecraftMetadata：未達使用者要求的邊界，不作最終方案。
- 把所有資料改成 map[string]any，或讓核心直接 type assert Minecraft 型別：使遊戲邏輯回流，不採用。
- 以動態插件平台解決 provider 選擇：目前沒有必要。

## Open Questions
格式與編輯／參數驗證範圍已定案：直接修改未發行格式而不升版；身份鎖定時點依 2026-11-26 決議，以 setup／首次執行而非建立判斷。後端只驗參數是否完整合法，不管 wizard 順序。具體 codec／payload 實作依計畫收斂，不把 raw bytes 或 client 聲明當成本機權威。

## Wizard Contract Discussion

- 使用者補充：wizard 的資料契約也要抽象化，由 request body 的參數與 server catalog cache 決定可見／可選欄位；前端仍可針對已適配遊戲使用專屬 group、版面或元件。
- 這擴張的是下一階段 wizard API／資料來源，不回溯修改已完成重構的範圍與證據。既有完成後導覽不因抽象化而被重設計。
- 建議由 provider 根據完整目前選擇回傳欄位描述、選項、預設值及驗證訊息，前端持有草稿並重送選擇；不先引入依賴伺服器 session 的 wizard 步驟狀態。
- server cache 優先儲存上游 catalog snapshot，而非使用者未儲存的唯一狀態。回覆須區分取得失敗與空選項；過期選項及上游變更不能靜默改掉使用者的精確版本選擇。
- 通用 describe／options 請求不採用設定、不執行安裝或啟動。實際採用沿用明確的 configuration mutation，並在提交時重新驗證 provider payload，不能把前端欄位顯示或 cache 當授權。
- 不要求前端做完全由後端驅動的表單渲染；遊戲適配介面可存在，但不得再維護第二套平台／版本相容性規則。
- API 回傳 groups／fields／options、參數診斷與 cache 狀態；前端決定畫面與順序，不建置 backend step state 或任意通用 renderer。

### 早期補充決議：步驟與平台切換（平台清空政策已被 2026-11-26 決議取代）

- Wizard 的抽象是資料契約，呈現、導航與互動流程仍由前端實作。使用者後續明確決定後端不管步驟順序，只收集足夠參數並驗證合法性；先前的後端步驟順序／拒絕設計不採用，不做 workflow engine。
- Platform 變更不是既有實例的一般編輯操作；需要整個 Instance 重新填寫、初始化，不採用欄位相依更新、舊平台 config 搬移或沿用舊欄位值的方案。
- 不記錄步驟歷史，也不接收 stepId／allowedSteps；描述可以接受未填完的任意順序資料，缺參數回診斷，提交時重驗所有必要參數及跨欄位約束。
- 使用者已確認重置範圍是整個 Instance，不只 provider 專屬設定。未提交草稿重建與已持久化實例的重新初始化仍是不同操作；此決議不授權刪除世界或其他 server root 檔案。

### 一次性初始化的產品定位（身份立即鎖定政策已被 2026-11-26 決議取代）

- 主要情境是將 Rootlet 放進既有模組包根目錄，透過 onboarding 快速採用該模組包的啟動方式，之後從 Console 啟動。
- 使用者預期初始化完成後維持該實例的組態，不把它設計成可任意更換 platform／modloader 的容器。不同 modloader 的 world 不保證相容，所以不提供沿用舊 world 的原地平台切換或自動轉換承諾。
- Wizard 屬於首次建立／明確重新初始化，不是運行中的遊戲切換器。儲存後的遊戲身份更換應拒絕一般更新；若未來提供重新初始化，必須是清楚分離的流程並重填全部 Instance 設定。
- 使用者已決定：Rootlet 不管理清理或遊戲／平台更換，不提供 reset、遷移、world 轉換或清理流程。需要重新初始化時由使用者自行刪除相關檔案；不加入「新 root 限制」或危險刪檔操作作為本次設計前置條件。不能宣稱刪除 Rootlet 設定即代表其他遊戲檔案或 world 已相容。
- 使用者已明確允許修改名稱、記憶體、argv 等日常 metadata/runtime 參數，只有遊戲身份與 platform 等固定。不把整份 Definition 鎖死；原有設定安全與 server-owned local state 保護仍保留。

## Next Step
規劃已記錄在 `.ramblings/plans/2026-11-25-game-neutral-core.md`，執行狀態在同名 checklist。決策阻擋已解除；實作時從契約核對與基線開始，不再重問升版、日常編輯或後端步驟問題。本輪不修改產品程式碼。
