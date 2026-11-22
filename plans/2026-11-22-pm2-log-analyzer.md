# 架構計畫 — pm2-log-analyzer

- 日期: 2026-11-22
- 狀態: Draft (只有設計, 尚未實作)
- 功能名稱: `pm2-log-analyzer`
- 觸發條件: daemon 啟動時, 設定目錄裡有 `AI_API_KEY`

## 1. 目標與範圍 (Goal & Scope)

### 1.1 需求

1. `pm2 daemon start` 時, 從設定目錄 (`~/.config/pm2/`) 讀 `AI_API_KEY`.
2. 有 key: daemon 內啟動 log analyzer, 對`每個 task` 讀取`增量 log` (incremental log,
   上次讀到的位置之後新增的內容), 交給 LLM 判斷有沒有問題.
3. 發現問題: 發一則`本機通知` (local desktop notification).
4. 沒有 key: 整個功能跳過, daemon 行為與現在完全相同.

### 1.2 不做 (Non-goals)

- 不做自動修復: analyzer 只觀察與通知, 不重啟, 不暫停, 不改任何 task.
  寫入路徑留在 `pm2 task ...` 與 `pm2 taskmanager` 的 `d` 鍵.
- 不做遠端推送 (Slack, email). 通知介面保留擴充點, 但第一版只有本機.
- 不回補 daemon 停機期間的 log. analyzer 只看「它活著時新增的內容」.
- 不做 workflow stage log 的分析. stage log 不在 `tasks/logs`, 第一版範圍只有 task.

## 2. 設定 (Configuration)

全部是`扁平 key` (flat key), 理由同 `web_port`: gosdk 的 `AutomaticEnv` 對巢狀 key
靜默無效. 來源依 gosdk 既有優先序: `settings.json` < `.env` < OS env.

| viper key       | env / `.env` 名稱 | 預設                          | 用途                                    |
| --------------- | ----------------- | ----------------------------- | --------------------------------------- |
| `ai_api_key`    | `AI_API_KEY`      | 空 = 功能關閉                 | 唯一的開關, 也是 credential             |
| `ai_provider`   | `AI_PROVIDER`     | agentsdk 預設 (`minimax`)     | agentsdk provider registry key          |
| `ai_model`      | `AI_MODEL`        | adapter 自己的預設            | model 名稱                              |
| `ai_base_url`   | `AI_BASE_URL`     | adapter 自己的預設            | 自架 / 相容 endpoint                    |
| `ai_interval`   | `AI_INTERVAL`     | `5m`                          | 兩次掃描之間的延遲, 下限 `1m`           |

規則:

- `cmd/daemon/start.go` 是`唯一`讀這些 key 的地方 (與 `WebConfig` 同一個模式),
  組成 `loganalyzer.Config` 交給 `daemon.Server`. daemon 套件不碰 viper.
- key 只在啟動時讀一次. 改 `.env` 之後要 `pm2 daemon stop && pm2 daemon start`.
  不做 hot reload: watcher 會讓「目前到底用哪把 key」變成需要查證的問題.
- `ai_api_key` `絕不`寫進 daemon 的 OS environ (`os.Setenv`). `BuildCommand` 在
  `BaseEnv` 為空時會繼承 daemon 自己的 environ, 一旦 setenv, 每個受管 task 都會拿到
  這把 key. credential 直接以 `provider.Options.APIKey` 傳給 agentsdk.
- `ai_provider` 不認得 / provider 建立失敗: analyzer 不啟動, daemon 照常運作, 原因寫進
  `daemon.log` 與 `DaemonInfo.Analyzer` (見 §6). 與 web plane 的 bind 失敗同一原則:
  附屬功能壞掉`降級`, 不讓 daemon 退出.

## 3. 架構總覽 (Architecture)

```mermaid
flowchart TD
    subgraph CLI ["pm2 daemon start --foreground"]
        CFG["cmd/daemon/start.go<br/>viper ai_* → loganalyzer.Config"]
    end

    subgraph Daemon ["Daemon Process"]
        SRV["daemon/server.go<br/>startLogAnalyzer() (key 為空 = no-op)"]
        PM["ProcessManager<br/>(實作 TaskLookup)"]

        subgraph LA ["daemon/loganalyzer (runtime)"]
            LOOP["scan loop<br/>每 ai_interval 一輪"]
            CUR["cursor 表 (in-memory)<br/>path → identity + offset"]
            DED["dedup 表<br/>task + fingerprint → last notified"]
        end

        LF["logfile.ReadSince<br/>(增量讀取)"]
        AN["loganalysis<br/>prefilter → redact → prompt → parse"]
        LLM["agentsdk core.Provider<br/>Generate()"]
        NT["desktop.Notifier<br/>terminal-notifier / osascript / notify-send"]
        J["~/.config/pm2/analyzer/findings/YYYY-MM-DD.jsonl"]
    end

    CFG --> SRV
    SRV -->|"New(cfg, lookup)"| LOOP
    LOOP -->|"Tasks() 快照"| PM
    LOOP --> CUR
    CUR --> LF
    LF -->|"Chunk"| AN
    AN -->|"候選 window"| LLM
    LLM -->|"JSON findings"| AN
    AN --> DED
    DED -->|"新問題"| NT
    DED --> J
```

### 3.1 為什麼是 daemon 內的 goroutine, 不是另一個 OS process

需求寫的是「start a process」. 設計上採 daemon 內的子系統 (subsystem), 與
`daemon/wfengine`, `daemon/web` 同級, 理由:

- analyzer 要的是`活的 task 清單` (哪些 task, log 在哪). daemon 內直接拿
  registry 快照; 獨立 process 要自己輪詢 `CmdList` RPC, 自己處理 daemon 不在的情況.
- 獨立 process 需要自己的 lifecycle: 誰啟動, 誰重啟, singleton 怎麼保證, `pm2 daemon
  stop` 怎麼帶走它. 這正是 daemon 已經付過一次代價解決的問題, 不該再解一次.
- 若把它註冊成一個受管 task, 它會出現在 `pm2 list`, 可以被 `pm2 task delete` 刪掉,
  也會被自己分析 —— 三個都不是想要的語意.

代價與處置: LLM HTTP 呼叫與 daemon 同 process. 以下三點把風險壓在 analyzer 內:

- 掃描 loop 以 `recover` 包住, panic 記一筆 `ERROR` 後該輪放棄, 下一輪照常 (同
  `wfengine` 的 panic containment).
- 每次 LLM 呼叫有自己的 `context.WithTimeout` (`60s`) 與 `provider.Options.Timeout`.
- loop 是 delay-between-passes, 不是固定週期: 一輪跑很久, 下一輪就晚開始, 不會疊.

## 4. 套件切分 (Package Layout)

| 套件                    | 職責 (一個 domain)                                                     | 依賴                                  |
| ----------------------- | ---------------------------------------------------------------------- | ------------------------------------- |
| `logfile` (擴充)        | `ReadSince(path, Cursor) (Chunk, Cursor, error)` — 增量讀取           | stdlib                                |
| `loganalysis/` (新)     | 分析 domain: prefilter, fingerprint, redact, prompt, 回應解析, Finding, findings journal | stdlib, `agentsdk/core`               |
| `desktop/` (新)         | 本機通知: 依平台挑指令, escape, 送出                                   | stdlib                                |
| `daemon/loganalyzer/` (新) | runtime: 掃描 loop, cursor 表, dedup 表, 呼叫上面三者               | `logfile`, `loganalysis`, `desktop`, `process`, `agentsdk/provider` |

import 方向 (無 cycle):

- `daemon/loganalyzer` 宣告自己的 `TaskLookup` 介面, `never` import `daemon`
  (同 `wfengine`).
- `loganalysis` 不知道 daemon, 不知道檔案路徑, 只吃 `[]Line` 吐 `[]Finding`. 它可以用
  假的 `core.Provider` 單獨測試.
- `desktop` 是葉節點, 誰都不 import. 不放進 `sysmon`: sysmon 只觀察不輸出.
- `daemon` → `daemon/loganalyzer` (只在 `server.go` 的 `startLogAnalyzer`).

`desktop` 不直接實作 gosdk `notify.Notifier`: 那個介面只有一個 `summary string`, 本機
通知需要 title / message / group 三個欄位. 等真的要接 Slack 時, 在 `loganalyzer` 加一個
轉接即可.

## 5. 資料流 (Data Flow)

### 5.1 一輪掃描

```text
for each task in lookup.Tasks():            // registry 快照, 只取 name + LogFile + ErrorFile
    for each path in {LogFile, ErrorFile}:
        chunk, cursor = logfile.ReadSince(path, cursors[path])
        cursors[path] = cursor
    window = loganalysis.Window{Task, Stdout: lines, Stderr: lines, Exits: 最近的非 0 exit}
    if !loganalysis.Worth(window): continue        // §5.3 prefilter
    window = loganalysis.Redact(window)            // §7
    if dedup.Seen(task, window.Fingerprint()): continue
    findings = analyzer.Analyze(ctx, window)       // 一次 LLM 呼叫
    for f in findings where f.Severity >= warning:
        journal.Append(f)
        if dedup.ShouldNotify(task, f.Fingerprint): desktop.Notify(...)
```

- 一輪內 task 依名稱排序, `依序`分析, 同一時間最多一個 LLM 呼叫.
- 每輪最多 `MaxCallsPerPass = 10` 次 LLM 呼叫; 超過的 task 留到下一輪 (cursor 不前進,
  見 §5.2).

### 5.2 增量讀取與 cursor

`Cursor = {Dev, Ino, Offset}`. 規則:

| 狀況                                         | 行為                                     |
| -------------------------------------------- | ---------------------------------------- |
| 第一次看到這個 path                          | 從`目前 EOF` 開始, 不分析既有內容        |
| identity 相同, size >= offset                | 讀 `[offset, EOF)`                       |
| identity 不同 (rotation 換檔) 或 size < offset | 從 byte 0 讀新檔                        |
| 檔案不存在                                   | 空 chunk, cursor 清空                    |
| 結尾不是換行                                 | 只交出完整行, offset 停在最後一個換行後  |

- 每次最多讀 `MaxReadBytes = 256 KiB`. 超過時只保留`最後` 256 KiB (問題通常在最近),
  並在 window 註記 `truncated_bytes`, 讓 LLM 知道前面有省略.
- cursor 只存在記憶體. daemon 重啟 = 所有 path 從 EOF 重新開始. 這是刻意的: 不需要
  持久化格式, 也不會在第一次開啟功能時把幾個月的舊 log 一次送去 LLM.
- 已知代價: 午夜 rotation 的瞬間, 舊檔最後一段若還沒被讀到, 就不會被分析 (它已被搬進
  `<task>.<date>.log`). 量很小, 且不影響之後的增量.
- `ReadSince` 放在 `logfile`, 不放在 analyzer: `logfile` 是 log 讀取的唯一 owner
  (Conventions: 「`logfile` owns log-file discovery」), 而且它知道自己 Writer 的行格式
  與 escape 規則.

### 5.3 Prefilter: 決定要不要花一次 LLM 呼叫

LLM 呼叫是唯一有實際成本的步驟, 所以`大部分 window 不該走到 LLM`. 一個 window 值得
分析, 當且僅當至少一項成立:

1. stderr 有新內容.
2. stdout 有行符合 `(?i)\b(error|err|fatal|panic|exception|traceback|failed|refused|timeout|denied|oom|killed)\b`.
3. 本輪期間 task 有非 0 exit (讀 `runhistory.RecentTasks`, 不另建來源).

不符合 = 安靜的正常 log, 直接略過. 送給 LLM 的內容不是整個 chunk, 而是:

- 每個命中行的前後各 `5` 行 context, 合併重疊區段.
- stderr 全部 (受 `MaxPromptBytes = 16 KiB` 限制, 超過取尾段).
- task 的 metadata: name, namespace, status, restart 次數, 最近 exit code.

### 5.4 Fingerprint 與去重 (dedup)

同一個錯誤每分鐘印一次, 不該每 5 分鐘通知一次, 也不該每 5 分鐘花一次 LLM 呼叫.

- 行正規化: 去掉 pm2 行首時間戳, 數字 → `N`, hex / UUID → `X`, 引號內字串 → `S`.
- window fingerprint = 正規化後命中行集合的 hash. 與上次 LLM 已分析過的 fingerprint
  相同 → 跳過 LLM (`LLMCooldown = 1h`).
- finding fingerprint 由 LLM 回傳的 `signature` 欄位正規化後 hash. 同 task 同 fingerprint
  在 `NotifyCooldown = 6h` 內只通知一次, 但仍寫入 journal (累計 `count`).
- 全域通知上限 `MaxNotifyPerHour = 6`. 超過時改發一則彙總「N 個 task 有新問題,
  見 `pm2 analyzer` 」 —— 避免一次大規模故障把通知中心洗版.
- dedup 表也只在記憶體; daemon 重啟後同一問題會再通知一次, 可接受.

## 6. LLM 介面 (Prompt Contract)

- 走 agentsdk `oneshot` tier: `provider.New(ai_provider, provider.Options{APIKey, Model,
  BaseURL, Timeout})` 取得 `core.Provider`, 每個 window 一次 `Generate`. 不用 agent
  loop, 不給 tool —— analyzer 不需要 LLM 能做任何事, 只需要它回答.
- system prompt 固定在 `loganalysis/prompt.go`, 要求只回 JSON:

```json
{
  "issues": [
    {
      "severity": "critical | warning | info",
      "signature": "一行, 穩定描述這個錯誤種類 (不含時間與數字)",
      "title": "<= 60 字元, 會成為通知標題",
      "summary": "1-3 句: 發生什麼, 影響什麼",
      "evidence": ["原始 log 行, 最多 3 行"],
      "suggestion": "一句建議的下一步"
    }
  ]
}
```

- 回 `{"issues": []}` = 沒問題. 只有 `critical` / `warning` 會通知; `info` 只進 journal.
- 解析失敗 (非 JSON, schema 不符): 記一筆 `WARN` (task, provider, model, 回應前 200 字),
  該 window 視為「已分析」以免無限重試, 不通知.
- LLM 呼叫失敗 (timeout, 401, 429): 記 `WARN`, cursor `照常前進` (不回補), 連續 5 次
  失敗後 analyzer 進入 `degraded`, 改成每 `30m` 才試一次, 成功一次即恢復.
  401 / 403 直接 `degraded` 並在 `DaemonInfo.Analyzer` 寫明 `credential rejected`.

`DaemonInfo` 加一個欄位, `pm2 daemon status` 印出來:

```text
Analyzer: disabled (AI_API_KEY not set)
Analyzer: enabled  provider=minimax model=<default> interval=5m last_pass=12:05:00 calls_today=14
Analyzer: degraded credential rejected (401) since 12:05:00
```

## 7. 安全與隱私 (Security & Privacy)

log 會`離開這台機器`送到第三方 LLM. 這是本功能最大的風險, 不是附帶的細節.

- 設定 `AI_API_KEY` 就是同意. 功能預設關閉, 沒有 key 不會有任何外送.
- 送出前 `loganalysis.Redact` 遮蔽常見 secret 形狀: `Bearer <token>`, `Authorization:`,
  `(?i)(api[_-]?key|token|secret|password|passwd)\s*[=:]\s*\S+`, `sk-...`, `ghp_...`,
  JWT (`eyJ...\.eyJ...`), URL 內的 `user:pass@`. 這是降低機率, 不是保證, 文件要照實寫.
- 不送 `AppConfig.Env` / `BaseEnv`: metadata 只有 §5.3 列出的欄位, 以逐欄投影建立
  (同 `daemon/web/view.go` 的 enumeration-not-subtraction 原則).
- findings journal `0600` (同 runhistory 理由: 內含 log 片段).
- 通知內容只有 task 名稱 + title + summary 第一句. 鎖定畫面可見的通知中心不放 evidence.

## 8. 本機通知 (Desktop Notification)

| 平台   | 指令 (依序嘗試)                                                     |
| ------ | ------------------------------------------------------------------- |
| darwin | `terminal-notifier -title -subtitle -message -group pm2-<task>`, 否則 `osascript -e 'display notification ... with title ...'` |
| linux  | `notify-send --app-name=pm2 <title> <message>`                      |
| 其他   | 只寫 `daemon.log`, 不報錯                                           |

- `-group pm2-<task>`: 同一個 task 的新通知取代舊的, 通知中心不堆疊.
- osascript 參數以 `on run argv` 形式傳入, 不把 message 拼進 AppleScript 原始碼 ——
  log 內容是不受信任輸入, 字串拼接等於 script injection.
- `pm2 startup` 安裝的是 user-domain LaunchAgent, 屬於使用者的 GUI session, 可以發通知.
  daemon 若以 system-domain 或無 GUI 的 ssh session 啟動, 通知會靜默失敗; 失敗記 `WARN`,
  不影響分析與 journal.
- 指令不存在 / 失敗: best-effort, 記 log, 不重試 (同 `autoSave` 契約).

## 9. 持久化 (State Directory)

```tree
~/.config/pm2/
└── analyzer/
    └── findings/
        └── <YYYY-MM-DD>.jsonl   一行一個 finding, 0600, 保留 14 天
```

- 格式與保留策略沿用 `runhistory` 的 day-file 模式 (append, rollover 時 prune).
  不寫進 `runhistory`: 那裡記的是「跑完的 run」, finding 是另一種事實.
- cursor 與 dedup 不落地 (§5.2, §5.4).

## 10. CLI 表面 (CLI Surface)

第一版只加`唯讀`指令, 讓通知被截斷時有地方看全文:

| 指令                         | 行為                                                    |
| ---------------------------- | ------------------------------------------------------- |
| `pm2 analyzer`               | 列出最近 24h 的 findings (task, severity, title, count) |
| `pm2 analyzer show <id>`     | 印出單一 finding 的 summary, evidence, suggestion       |

- 直接讀 journal 檔, 不經 daemon RPC —— 同 `pm2 logs monitor` 讀檔不讀 socket 的理由.
- 沒有 short alias (alias 表是產品決定, 不是預設延伸).
- `pm2 daemon status` 的 `Analyzer:` 行是唯一走 RPC 的部分.

## 11. 分層交付 (Delivery Layers)

每一層都是可以獨立運作的產品, 下一層疊在上一層之上.

1. `L1 端到端最小版`: 設定讀取 + `logfile.ReadSince` + prefilter + 單次 LLM 呼叫 +
   desktop 通知 + `DaemonInfo.Analyzer`. 沒有 dedup, 用「每輪每 task 最多一則通知」頂著.
2. `L2 成本與噪音`: fingerprint, LLM cooldown, notify cooldown, 每小時上限, degraded 模式.
3. `L3 可追溯`: findings journal + `pm2 analyzer` / `show`.
4. `L4 (選做)`: 每個 app 的 opt-out (`ai_analyze: false` in ecosystem), web dashboard 顯示 findings.

## 12. 測試 (Test Plan)

- `logfile`: `ReadSince` 對 append, truncate, 換 inode, 不完整行, 超過 `MaxReadBytes`.
- `loganalysis`: prefilter 真值表; 正規化讓「只差時間戳 / PID」的兩行同 fingerprint;
  redact 對每種 secret 形狀; 假 provider 回非 JSON / 空 issues / 多 issues.
- `daemon/loganalyzer`: 假 `TaskLookup` + 假 provider + 假 notifier —
  - `TestNoKeyStartsNothing`: key 為空, 不建 provider, 不起 goroutine.
  - `TestKeyNeverReachesTaskEnv`: analyzer 啟用後啟動一個 task, 其環境變數沒有 `AI_API_KEY`.
  - `TestQuietLogMakesNoCall`: 只有正常 stdout, LLM 呼叫次數為 0.
  - `TestRepeatedErrorNotifiesOnce`: 同錯誤連續 3 輪, 通知 1 次, journal count 3.
  - `TestProviderFailureAdvancesCursor`: LLM 失敗後下一輪不重送同一段.
  - `TestPanicInPassIsContained`: provider panic, daemon 存活, 下一輪照常.
- `desktop`: 以 PATH 上的 shim script 驗證參數, 確認 message 內的 `"` 與 `'` 不會變成程式碼.

## 13. 待決事項 (Open Questions)

1. `AI_PROVIDER` 未設時用 agentsdk 預設 `minimax` 是否 OK, 或要強制必填?
   (只有一把 `AI_API_KEY` 時, 無法從 key 本身判斷是哪家的.)
2. 是否第一版就要 per-app opt-out (§11 L4)? 若某些 task 的 log 確定含個資, 應提前到 L1.
3. `ai_interval` 預設 `5m` 是成本與時效的折衷; 需要更即時 (例如 crash 當下) 的話,
   可在 `onProcessExit` 非 0 exit 時對該 task 觸發一次立即掃描 —— 是否納入 L2?
