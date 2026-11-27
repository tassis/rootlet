# Frontend State Cleanup Brief

## Goal

保留目前外觀、導航與建立／匯入／編輯契約，補齊 editor 非同步回覆的生命週期保護，讓欄位政策與 onboarding 草稿操作更清楚、可維護。

## Context

- 基線是 `c9edbbe refactor: organize backend handlers and schema construction`；規劃時工作樹乾淨。
- 使用者認可整體架構，先要求前端整理 plan，後續已明確指示開始實作；實際起始296b2a1 相較規劃基線只新增 LICENSE。
- 前輪建立／匯入／runtime 功能已存在；靜態檢視發現待驗證的 stale callback 風險，以及依 label 文案套用 readonly 的脆弱接線，不能把風險直接宣稱為已重現故障。
- Product Foundation mission 保持 paused，Instance Declaration Cutover deferred 工作不恢復。本輪是獨立維護工作，不更改既有 mission／checklist 的完成證據。

## Assumptions

- `web/src/lib/onboarding-draft.js` 的 generation、request identity、submit freeze 與 authority recovery 是應保留的安全邊界。
- 新建／匯入的 pre-authority session 與既有設定的 revision/dirty editor 責任不同，不需要合成同一狀態機。
- Svelte 5 runes、SvelteKit 3、靜態 SPA／Go embed、package import aliases 保持不變。

## Scope

1. 以可控晚回覆案例檢查並補強 `InstanceConfiguration.svelte` 的 configuration/inventory reads、dirty microtasks 與元件卸載保護。
2. 將 launch target readonly 改成欄位直接宣告，不再掃描 label／heading 文案推導政策。
3. 集中 onboarding 完整快照載入／reset、raw argv 遷移等重複操作，不改 ordinary edit／selection／submit 的語意。
4. 展開壓縮模板／分支，釐清 layout 的 onboarding request 命名；不更換 polling、authority ownership 或 modal 流程。
5. 用既有 browser suites 和聚焦 editor cases 驗證表單、未儲存資料與權威確認。

## Non-goals

- 不重做 UI、不改欄位名稱／預設／layout、不按 Managed/JAR/Script 拆成各自的狀態元件。
- 不新增 state-management 套件、通用 request scheduler、workflow engine、全域 editor singleton 或大量 helpers/types/views 檔案。
- 不增加普通設定頁的 Java 安裝入口或重做 runtime library；維持 Onboarding／Settings 共用 `JavaRuntimeLibrary.svelte`、普通 Instance editor 使用自己 Refresh 的現有分工。
- 不變更 backend API／OpenAPI／schema／identity 政策，不增加 reset、清理、遷移或 world conversion。
- 不自動 commit、push、部署或重啟使用者服務。

## Constraints

- 讀查的 late success/error/finally 與 dirty 通知不得改到已卸載／被取代的 editor 或另一頁的共享 dirty guard。
- configuration reads 與 inventory reads 的 request ownership 獨立；掃描 runtime 不應取消描述驗證或丟掉正在輸入的文字。
- config 取得後可先使用 editor，不等待 inventory；scan pending 不是 unavailable，選中的 runtime ID 不因此改為 Auto。時序測試走跨元件離開／重開等既有操作，不為不存在的同元件重複掃描新增產品入口。
- write 已送出不能當成可取消 read；成功儲存不能被 readiness refresh 失敗改判成未儲存，也不能讓舊 callback 關掉新的 editor／清掉新草稿。
- 只有明確載入新快照才清 presentation state；一般輸入、platform/method 選擇不做完整 reset。
- 匯入值、刻意清空、未完成引號、缺失 runtime ID、Hook／argfile／installer／minimumVersion 原樣保留。
- Onboarding 切換 stdin 的 command 目前是空字串；普通 configuration editor 是 `stop`。相似但不相同，不以去重為由改預設。

## Chosen Direction

先修可重現的非同步資料安全，再改 declarative readonly，之後才整理 onboarding 內部操作和命名／排版。邏輯仍靠近所屬元件／領域；優先使用少數元件內具名操作，不為每個狀態建立新檔案。真正相同且有多個 caller 的純邏輯才考慮放進既有 shared module。

## Alternatives Considered

- 把所有 editor 合成一套 controller：會混淆 pre-authority recovery 與 post-authority revision/dirty，暫不採用。
- 按每個 launch method 拆元件：共享輸入、lookup fencing 和匯入保留更容易分散，暫不採用。
- 只做格式化：能改善閱讀，但沒有處理 stale read 和文案驅動 readonly 的主要風險。
- 以單一 generation 取消所有操作：會錯取消獨立 inventory，且可能丟掉已成功 write 的確認，不採用。

## Open Questions

沒有等待使用者決策的阻擋。晚回覆情境需在實作 Task 2 先取得重現證據；目前只是靜態風險評估。layout 的既有 reopen 行為先保留，不能只因 counter 持續大於零就認定為 bug。

## Next Step

規劃見 `.ramblings/plans/2026-11-26-frontend-state-cleanup.md`，實作與驗證證據見同名 checklist。六項任務已完成並驗證，使用者後續明確要求整理提交，提交範圍為本輪 frontend、tests 與三份工作紀錄。未部署；不能把此 brief 取代實際 checklist 證據。
