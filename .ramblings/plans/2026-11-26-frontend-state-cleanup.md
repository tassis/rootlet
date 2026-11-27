# Frontend State Cleanup Maintenance Plan

**Goal:** 維持正常外觀、導航與資料契約，補齊 editor 非同步安全，將唯讀政策與 onboarding 草稿操作整理成清楚的局部責任。
**Current Risk:** 中高。Instance editor 的 late reads／dirty microtasks 缺少一致 ownership 保護；readonly 依賴畫面文字；多個 onboarding reset 路徑容易漏清或錯搬 raw argv。這些是靜態發現，執行時先重現，不把猜測當故障。
**Approach:** 按基線、async 安全、declarative readonly、草稿 presentation 收斂、可讀性與整體驗證分六個小切片。相關狀態和 UI 保持同領域，不按技術型別或 launch method 拆大量檔案。正常流程不重設計，只修有證據的 stale-callback 問題。
**Verification Strategy:** Svelte MCP 文件／autofixer、Node 業務 tests、可控延遲 read 的真實 DOM cases、既有四個 onboarding/import browser cases，以及 npm check/build 和 make test；read 與 write 的確認、dirty、revision、focus 和 DOM geometry 分別驗證。
**Parent Mission:** None；`.ramblings/missions/2026-11-23-rootlet-product-foundation.md` 僅為 paused 歷史背景，不恢復其 phase。
**Parent Phase:** N/A，獨立維護工作。

---

**Execution State:** `.ramblings/checklists/2026-11-26-frontend-state-cleanup.yaml`
**Planning Input:** `.ramblings/briefs/2026-11-26-frontend-state-cleanup.md`
**Code Baseline:** `c9edbbe`；規劃時已確認工作樹乾淨，沒有在這輪規劃重跑產品測試或啟動服務。
**Execution Gate:** 原本僅交付規劃；使用者已在後續訊息明確指示開始實作。執行狀態以 checklist 為準，開始時先核對新基線，不自動 commit／部署。

## 必須保留的契約

- Game 和 deployment method 獨立；共同輸入、刻意清空及未完成 argv quote 不因 lookup 或切換丟失。
- 建立不等於 setup。未使用可編輯；Managed/Hook setup 或 external 首次執行後由後端鎖 identity；日常 name/heap/argv/runtime 仍可離線編輯。
- Managed 新建 Auto、不選 Java major；JAR runtime 選單／管理視窗與 `server.jar` 初始值不變；不重新加最低 Java 版本輸入。
- Import 先帶入 Create，按 Create 才建立；匯入空值、精確版本、Hook、argfile、installer、minimumVersion 及 root source revision 不變。
- 讀查可忽略晚回覆，write 不能當作可取消讀查；未知結果不盲目重送。既有 onboarding exact-authority recovery、revision/CAS、read-only server-owned policy 都保留。
- 回覆 ownership 必須涵蓋 success、catch、finally、queued dirty callbacks，以及 await 後的導航／close；不能只保護其中一段。
- 不把 layout 的 authority/polling 搬進表單，不把兩個 editors 合成同一狀態機，不引入全域 mutable editor store。
- `../` authored frontend imports 禁止；跨目錄使用 `#components/*`、`#lib/*`。不手改 `.svelte-kit`／`dist`。
- 不改 backend、API／OpenAPI／持久化格式、驗證或 source ownership；不新增 dependencies、危險清理或部署動作。

## Task 1：記錄可重入的基線與驗證入口

**Why / Risk:** 低；先區分目前已存在的行為、靜態風險與本輪要新增的保護，避免以舊測試結果當新證據。

**Files:**
- Read: `web/src/lib/components/{InstanceConfiguration,InstanceOnboarding,JavaRuntimeLibrary,InstanceManifestDialog}.svelte`、`web/src/routes/{+layout.svelte,instance/+page.svelte,settings/+page.svelte}`。
- Read: `web/src/lib/{onboarding-draft.js,onboarding-flow.js,arguments.js,rootlet.ts}`、`web/src/lib/api/rootlet.ts`、`AGENTS.md`、`Makefile`、`web/embed.go`。
- Verify: `web/test/{arguments,onboarding-draft,onboarding-flow,onboarding-browser,import-browser}.test.js`；Update: 本 checklist 的 baseline evidence。

**Steps:**
1. 確認實際起始 commit/status；若 c9edbbe 後有相關修改，重讀差異而不是 reset／覆蓋。
2. 載入 Svelte skills，先 MCP list-sections，再讀 state/derived/props/attach/lifecycle/導航相關文件。
3. 列出讀取 channel、write 確認、dirty writer、完整 reset 與 ordinary selection 的 owner；特別記錄兩種 stdin command 預設不同。
4. 在 `web/` 跑 `npm test`、`npm run check`、`npm run build`，記錄 opt-in browser 的 skip，不宣稱已驗 DOM。

**Completion / Re-entry:** 有具體 commit、檔案狀態和可重跑命令；baseline failure 如有需先分類，不能改期望隱藏。僅重讀／驗證，不靠重建草稿或改 UI 排除競態。

## Task 2：補齊 Instance editor 的 async ownership 與 dirty 保護

**Why / Risk:** 高；晚回覆可能清掉另一頁 dirty guard，當前 read 也可能覆蓋請求後新輸入。簡單加一個全域 counter 不足以保護獨立 reads 和 write 確認。

**Files:**
- Modify: `web/src/lib/components/InstanceConfiguration.svelte`。
- Read only: `web/src/routes/settings/+page.svelte` 的既有 disposal/generation 保護、`web/src/routes/instance/+page.svelte` 的 shared dirty/revision 凍結、`web/src/routes/+layout.svelte` 的 authority/導航 guard。
- Create: `web/test/instance-editor-browser.test.js`；只新增 editor 安全場景，不另建 UI 測試框架或 package。

**Steps:**
1. 先在新 browser case 控制 GET configuration/inventory 的回覆順序，重現舊 Instance read 在切頁後清 dirty 的情境，記錄 baseline 實際結果再改產品。
2. 拆開目前 `Promise.all` 對 configuration/inventory 的等待耦合，config 成功即可使用 editor；inventory 獨立載入／失敗不阻擋已取得的設定。用元件 disposal 與每個 read channel 的 request identity 保護 `load()`／`refreshJavaRuntimes()`；文字編輯不能取消 scan。掃描未完成保留已選 runtime ID 並明示 pending，不把未知當成 unavailable 或改成 Auto。
3. 配置 read 記住開始時的 draft/editor epoch；若期間已有新輸入，不可默默 `applyDocument()` 替換草稿／baseline。保留新輸入，讓使用者明確 Reload；不要把 pending 當成移除／重建 dialog 的理由。
4. `reportDirty()` 的 queued callback 只能對仍有效的 editor 發布；stale catch/finally 不能清新請求的 loading/error/scanning 或新頁 dirty。
5. 審核 `save()`／`manifestSaved()`：write 不納入可取消 read。成功保存與全域 authority/readiness 通知分開處理；晚確認可以更新正確全域狀態，但不得套用到新 editor、清新草稿或呼叫舊 `closeEditor()` 導航。await 前後都需檢查 UI owner；refresh 失敗不改判 persistence 失敗，不新增自動 retry。

**Verification:**
- 新 case 自行啟動隔離 binary/root；hold 舊 config GET → 切到 Settings 並輸入目錄 → release 舊 GET → 導航仍有 discard prompt、文字仍在。
- 使用真實可觸發路徑：editor A 的 read/scan 尚未完成就切頁，再 remount editor B、完成 B 後才 release A；舊成功／舊失敗不得改 B 的資料、options 或 busy/dirty。可透過既有公開 API 在兩次讀取間更新 owned fixture revision，讓 A/B 結果有實質差異。
- hold 初次 inventory、先完成 config GET；editor 必須可使用。輸入 heap/argv 或保留已選／缺失 runtime，再 release scan，驗文字、選擇與 dirty 仍在；inventory error 同樣不能把有效 config 變成整頁失敗。
- 原 UI 以 `runtimeScanning` 防止同元件重複掃描，也沒有一般 UI 的 config read A/B 入口；不為測試製造不存在的重複操作、公開內部函式或新增產品 debug API。request identity 的保護仍保留，案例以跨 lifecycle／既有入口為準。
- 製造 PUT 已在真實 fixture root 保存但 response 延後，透過正常導航確認離開後重新開 B 並輸入；release A，確定 B dialog/dirty 保留、沒有重送 PUT 或舊全域 revision 造成的假 external-change banner。readiness refresh 失敗不改判 persistence 失敗。此項不擴張成新的 post-authority recovery engine。
- 同一個 mounted editor 的 PUT ACK 延後時，以公開 API 產生較新 revision，透過現有 Java Refresh 取得全域新 authority；舊 ACK 不得回退該權威／baseline 或關掉表單。正常 confirmation 後若 refresh 又觀察到更新的 authority，同樣保留表單及真正的 external-change 警示，交由明確 Reload；revision 只做相等比較，不假設 hash 有時間順序。
- `npm test`、`npm run check`、changed Svelte autofixer；依下方 binary/opt-in 命令跑新 case。

**Completion / Re-entry:** 可控時序場景已實測，跨頁 dirty、read ownership 與已成功 write 的處理有分別證據；不是只看到 disposed flag 就結案。

## Task 3：將 launch target 唯讀政策直接宣告在欄位

**Why / Risk:** 中；label／heading 是文案，不應決定欄位能否編輯。移除 DOM heuristic 不能順便鎖死日常參數。

**Files:** Modify `web/src/lib/components/InstanceConfiguration.svelte`、`web/test/instance-editor-browser.test.js`；Read `web/src/lib/rootlet.ts` 及 `web/test/onboarding-browser.test.js` 的 used-instance guard。

**Steps:**
1. 在現有 Server JAR、Unix/Windows script、Executable target 欄位直接綁定 server-owned `document.identityLocked` 與說明 title；執行中整個 fieldset 的 disabled 規則保持。
2. 保留 `updateJava()` 的 target guard 和 backend 拒絕寫入契約，移除 `attachDialog()` 讀取 label/heading、regex 和逐個設定 readOnly 的程式。
3. attach 只負責 show/close 生命周期，不追蹤 draft，typing／欄位政策更新不能重新 show/close modal。必要測試 selector 使用既有語義或穩定 data-field，而非讓顯示文字充當產品政策。
4. 不新增目前沒有的 argfile editor，不改 public flag 來源；前端 readonly 是 UX，不當成安全授權。

**Verification:**
- JAR/script/exec 在 unused 與 used payload 下的現有 targets 分別可編輯／readonly；name/heap/argv/runtime 在 offline used 時仍可編輯，running 時維持禁改。
- UI-only 多 family fixtures 明確標示，不能宣稱它們實際執行過 Java。至少 generic exec 沿用真實 Start/Stop→identityLocked→API409 的既有 case。
- Source 檢查確認不再用 label/heading regex 決定鎖定；透過既有 open/close/reload 狀態轉換重新渲染並驗 readonly。不要靠手動改 DOM 文案冒稱驗證政策。資料輸入時 DOM/focus 持續、dialog 不重建。
- `npm test`、`npm run check`、changed Svelte autofixer、新 editor case 與既有 onboarding browser case。

**Completion / Re-entry:** 欄位本身可讀出完整 readonly 原因，無文案推導政策，所有原有日常可編輯欄位仍可實際保存。

## Task 4：收斂 onboarding reset 與 raw argv 遷移操作

**Why / Risk:** 中高；reset 路徑重複但不完全相同。若把一般輸入、selection 和明確快照載入混在一起，會退回之前的輸入遺失／stale canSubmit 問題。

**Files:** Modify `web/src/lib/components/InstanceOnboarding.svelte`、`web/test/onboarding-draft.test.js`；只有有明確必要時修改既有 `web/src/lib/onboarding-draft.js`；Read `web/test/import-browser.test.js`。

**Steps:**
1. 在同一元件內集中一個具名 presentation-reset 操作，服務 `loadSavedDraft()` 與 `applyImport()`；它管理 remembered selections、loader pins、raw argv/error、submitted/conflict 等清理，兩個 caller 仍明確設定各自來源／configuration／phase。
2. 將 selection 的 raw argument text/error 搬移整理成局部具名操作；保持未完成 quote、跨 family 共用 argv、JVM/Hook args 的正確歸屬，不遍歷所有 errors 來授權 submit。
3. `session.reset/choose/edit/query/submit` 的安全界線不合併：只在明確新快照 reset，ordinary edit/selection 不清整份 presentation；pending lookup 留展示 options，但舊 canSubmit 不授權新草稿。
4. Imported/saved 值不套新建 suggestions；空白／精確版本／loader 清空記憶／缺失 runtime ID／Hook/argfile/installer/minimumVersion 都保留。request generation、import fence、submit freeze 和 exact-authority recovery 保持原 owner。
5. 不按 launch method 拆新元件、不新增全域 editor singleton。argument parsing 已共用 `arguments.js`，不要再抽一層相似 wrapper；stop policy 的兩種 stdin 預設照原值，不作表面去重。

**Verification:**
- 擴充既有 business cases，分別驗 new/saved/import snapshots 載入後舊 presentation 被清理；一般文字、方法／平台切換不誤清新輸入；慢舊 describe/inventory 不能放回舊狀態。
- malformed quote → switch Script/JAR → 修復，可保留 raw text 並阻止錯誤提交；Hook argv 不污染 server/JVM argv。
- 跑 `npm test`、`npm run check`、autofixer，然後重跑既有 root/upload import 和 ordinary/Managed 四個 browser cases；匯入及 response-loss case 不得改弱以遷就整理。

**Completion / Re-entry:** reset/migration 有單一可追蹤入口，正常編輯仍由原 session 掌握；不是把所有旗標打包進新的龐大 state machine。

## Task 5：最後處理模板可讀性與 layout intent 命名

**Why / Risk:** 低至中；只在安全切片完成後做閱讀改善，避免大量排版 diff 淹沒功能修正。

**Files:** Modify `web/src/lib/components/{InstanceConfiguration,InstanceOnboarding}.svelte`、`web/src/routes/+layout.svelte`；Read `web/src/lib/onboarding-flow.js`、`web/test/onboarding-flow.test.js`、`web/src/lib/rootlet.ts`。

**Steps:**
1. 展開 touched sections 的一行模板與 nested ternary，保留 DOM 層級、label/control 關聯、accessible names、事件、CSS 和驗證預留空間，不引入另一套 component library／通用 field renderer。
2. 將 layout 的 `onboardingVersion` 改為能表達「重建請求識別」的 `onboardingRequestId`，`onboardingImport` 命名為 import seed，更新所有 caller；以短註解說明目前 restart 是 entry context，而非會自動消費的 event。
3. 保留 counter/rekey、初次進入／明確重開／import handoff／Later 的現有行為。不因 counter 大於零就自行重設旗標；若出現實際可重現 reopen 問題，先記錄 case 再作有界修正。
4. polling、logs cursor、authorityEpoch、confirmed initialization 和 server actions 留在 layout；不在這輪搬成新框架或第二份全域狀態。

**Verification:**
- 既有 flow tests 的業務結果不變；先後執行首次 prompt、Later、toolbar reopen、direct import URL、取消與再次 import，確認 modal 數量及 seed 正確。
- 桌面1280x900／窄畫面390x844 維持 deployment 同列、first field 可見、validation前後控制項幾何穩定與焦點；使用既有 browser assertions，不以格式化理由改期望。
- autofixer 覆蓋每個 changed Svelte，`npm test`、`npm run check`、`npm run build`、`git diff --check`。

**Completion / Re-entry:** 閱讀不需展開多層單行分支才能追操作，元件／檔案數未因技術型別或 form section 人為增加，無可見流程或外觀改動。

## Task 6：整體驗證、證據與停止條件

**Files:** Read all touched source/tests、`Makefile`、`web/embed.go`；Update 本 checklist 的每項實測、限制與最終狀態。Backend source、paused mission 與前輪完成 checklist 不修改。

**Run from `web/`:**
```sh
npm test
npm run check
npm run build
```

**Run from project root:**
```sh
make test
ls -d /tmp
mkdir -p /tmp/opencode
ls -d /tmp/opencode
go build -o /tmp/opencode/rootlet-frontend-cleanup ./cmd/rootlet
git diff --check
```

**Run from `web/`, only after rebuilding embedded binary:**
```sh
ROOTLET_EDITOR_BINARY=/tmp/opencode/rootlet-frontend-cleanup ROOTLET_BROWSER_ARGS=--no-sandbox node --test test/instance-editor-browser.test.js
ROOTLET_IMPORT_BINARY=/tmp/opencode/rootlet-frontend-cleanup ROOTLET_BROWSER_ARGS=--no-sandbox node --test test/import-browser.test.js
```

新 editor runner 沿用 import runner 的隔離模式：先冪等確認／建立 `/tmp/opencode/` parent，不更動其中既有內容，再 mkdtemp 產生 owned throwaway roots、自行啟停本次 binary、`--listen 127.0.0.1:0`、等待真實 startup/readiness、獨立 browser sessions；不指向既有 URL/root。

Editor cases 不能直接拿空 root 開設定頁：先透過既有公開 bootstrap API 或真實 Create flow 建立各 case 的有效 configuration，讀回 definition/local/revision 並確認 offline/PID0，再進 editor。未使用 JAR/script/exec fixtures 走合法首次建立；used 多 family readonly 若以 transport payload 呈現，明確標為 UI fixture，不偽造 client 可寫 private lock。真實 exec 鎖定沿用 owned root 的 Start/Stop 案例；沒有執行 Java 的案例不得宣稱已驗 Java 首次執行。

普通 browser suite 則另外啟動兩個全新、未初始化 root 的相同 binary，從 stdout 取得動態 URL，分別 export `ROOTLET_ONBOARDING_URL` 與 `ROOTLET_MANAGED_URL` 後執行：
```sh
test -n "$ROOTLET_ONBOARDING_URL" && test -n "$ROOTLET_MANAGED_URL" && ROOTLET_BROWSER_ARGS=--no-sandbox node --test test/onboarding-browser.test.js
```

**Completion:**
- 所有實際執行的 unit/check/build/Go suites 通過；預設 npm browser skip 不算 DOM 證據，opt-in suites 必須有實際 pass 且不是 skip。
- 新 editor race／readonly cases、既有四個 browser cases 均有新紀錄；write 已確認、dirty、focus、import source、setup/identity boundary 分開驗證。
- 模擬 inventory、policy 或失敗 transport 明確標示；不以此宣稱真實 Java 安裝／Minecraft 啟動。實際 generic process 只在 owned fixture root 中啟動並確實 Stop。
- 本次 sessions／Rootlet processes 關閉前檢查 offline/no owned game PID；runner 等待 child exit。無使用者 root、原始宣告、既有服務或其他 sessions 修改。
- 逐任務寫回 checklist，再確認 diff 只含本計畫 frontend/tests/artifacts、無 API／backend/schema/dependency 變動。不得自動 commit/push/deploy。

### 無 automation 時的明確 fallback

若 agent-browser／Chromium 不可用，先記錄實際缺少的能力與恢復條件。可用瀏覽器 DevTools 在同樣隔離且已建立有效 authority 的 root 控制 fetch：hold Instance GET、切到 Settings 輸入、release舊回覆、測試 discard guard；hold 初次 inventory、完成 config 並編輯 argv，或離開／重開後逆序 release 舊新 lifecycle 的回覆；使用明確標示的 used payload 檢查各 target readonly 與 daily fields。再逐一手動走普通／Managed、root／upload import、Later/reopen 與明確 Create，記錄觀察與檔案前後狀態。

若這些手動時序／DOM assertions 也無法完成，Task6 保持未完成，記 blocked_by／unblock_when／next_action；不能以 npm unit pass 或舊 session 證據宣稱前端安全和焦點／幾何已驗證。網路 catalog 或 Java 平台限制分別記錄，不改產品期望來取得綠燈。

## Resume

從本 checklist 第一個 pending、依賴已完成的 task 接續；先檢查 code 是否已做及 evidence 是否仍對應當前版本，再開始。文件存在只代表規劃完成，非 implementation completion，也不恢復任何 paused/deferred mission 工作。
