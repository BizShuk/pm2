# 架構計畫 — pm2 hooks 與 metrics

- 日期: 2026-12-01
- 狀態: 已實作 P1-P6 (2026-12-01); 部署與線上驗證待做, 見 §11
- 功能名稱: `pm2-hooks-metrics`
- 相關: [2026-07-23-pm2-event-stream.md](2026-07-23-pm2-event-stream.md) (CloudEvents 推播面, phase 名稱一對一對應)

## 1. 目標與範圍 (Goal & Scope)

### 1.1 需求

1. daemon 內有一組固定的 `hook phase`, 每個 task 生命週期事件在一個明確的點發出.
2. 使用者可在 ecosystem file 對 task 註冊 hook (例如 `failed` 時跑一條指令).
3. pm2 依工作區 SRE 標準把 metric `push` 到 VictoriaMetrics, 共用的 `sre-task` dashboard
   選 `service=pm2` 就有資料.
4. Grafana 有一張 `pm2 · Overview`, 分三個 row: Daemon, Task Registry, Task.
5. 現有的 Slack 失敗通知與新的 metric 都改成`內建 hook`, daemon 只有一個事件出口.
6. 告警走工作區既有路徑 `Grafana-managed rule -> Alertmanager -> Slack #grafana`.
   pm2 現有的 Slack 直送 (`SlackConfig`) `暫時保留`, 與 Alertmanager 並存 (見 §6.4).

### 1.2 不做 (Non-goals)

- 不做 pull: 不開 `/metrics`, 不改 VM scrape 設定. 工作區標準是 OTLP push.
- 不做全域 hook 設定檔. 第一版只有 ecosystem 內 per-task 的 `hooks`.
- 不做 webhook 型 hook. 需要時由使用者在 shell hook 內 `curl`.
- hook 不能改變 run 的結果, 不能阻擋 run, 也不能重試 run.
- 不實作 event-stream 計畫的 socket 訂閱面; 本計畫只保證 phase 名稱可以直接對應過去.

## 2. Hook phases

subtask 不另外取 phase 名稱, payload 的 `scope` 區分 `task` / `subtask`.

| phase | 觸發點 (現有程式位置) | 說明 |
| --- | --- | --- |
| `start` | `launchProcess` spawn 成功; `Engine` claim run; subtask spawn | 含 `trigger`: `manual` / `cron` / `watch` / `restart` / `resurrect` |
| `success` | `onProcessExit` exit 0; run 全部 subtask 成功 | |
| `failed` | 非 0 exit, signal, `timeout`, spawn 失敗 (`launch_fail`) | 含 `reason`: `exit` / `signal` / `timeout` / `launch`; 最後 10 行 log |
| `skipped` | `triggerCron` 因 run 仍在進行而略過 (`cron_skip`); wfengine single flight 略過 | |
| `end` | 每次 run 結束, 在 `success` / `failed` 之後; stop 取消的 run 也發 | `status`: `success` / `failure` / `timeout` / `cancelled` |
| `restarting` | 常駐 process 意外結束, 準備自動重啟 | 第幾次, `max_restarts` |
| `errored` | 重啟次數用完 | |
| `registered` / `paused` / `resumed` / `deleted` | `StartApp`, `Engine.Register`, `PauseByName`, `ResumeByName`, `DeleteByName` | 操作類, v1 只給內建 hook (metrics) 用 |
| `daemon_start` / `daemon_stop` | `Server.Listen` 完成; `KillAll` 結束前 | 只給內建 hook 用 |

`stop` 不是 phase: 手動 stop 以 `end` + `status=cancelled` 表達, 不留兩個出口.

### 2.1 Payload

```go
// package hook
type Event struct {
    Phase     Phase     `json:"phase"`
    Scope     string    `json:"scope"`      // "task" | "subtask" | "daemon"
    Task      string    `json:"task"`       // full key: "Default:Backup - Daily" or ".../load"
    RunID     string    `json:"run_id,omitempty"`
    Trigger   string    `json:"trigger,omitempty"`
    Status    string    `json:"status,omitempty"`
    Reason    string    `json:"reason,omitempty"`
    ExitCode  *int      `json:"exit_code"`  // nil = unknown, never 0
    PID       int       `json:"pid,omitempty"`
    Duration  float64   `json:"duration_seconds,omitempty"`
    Restarts  int       `json:"restarts,omitempty"`
    LogTail   []string  `json:"log_tail,omitempty"`
    Host      string    `json:"host"`
    Time      time.Time `json:"time"`
}
```

`ExitCode` 沿用 runhistory 的 `*int` 規則: 未知不能讀成成功.

## 3. Hook 機制

### 3.1 套件與方向

- 新 leaf package `hook/`: `Phase`, `Event`, `Bus`, `Handler` interface. 只依賴 stdlib.
- `daemon` 與 `daemon/wfengine` 持有 `*hook.Bus` 並 `Emit`; `hook` 不 import 任何 daemon 套件.
- 內建 handler 各自一個 package: `hook/slack` (`daemon/notify.go` 搬入, 行為不變), `hook/alertmanager` (§6.3), `hook/metrics`, `hook/shell`.

### 3.2 派送規則

| 規則 | 內容 |
| --- | --- |
| 非同步 | `Emit` 只把 event 放進每個 handler 的 bounded channel (容量 256), 立即返回 |
| 不持鎖 | `Emit` 一律在 registry lock 釋放後呼叫; handler 不得回呼 registry |
| 順序 | 每個 handler 一個 goroutine, 同一 handler 內依 emit 順序處理 |
| 滿了 | 丟棄並計數 `pm2_daemon_hooks_total{status="dropped"}`, 不阻塞 run |
| 失敗 | best-effort: 記 log (`phase`, `task`, `handler`, `err`), 計數, 不回傳給 RPC; 與 `autoSave` 同一契約 |
| 關閉 | `KillAll` 在 `WaitForExits` 之後 `Bus.Close(grace=3s)`, 讓 `end` / `daemon_stop` 送出 |

### 3.3 使用者 hook (shell)

ecosystem 只在`頂層 task` 宣告; subtask 的事件交給所屬頂層 task 的 hook, 以 `scope` 區分.
subtask 寫 `hooks` 是 load error (沿用 `Stage.UnmarshalJSON` 的 unknown key 拒絕).

```js
{
  name: "Backup - Daily",
  script: "./backup.sh",
  cron: "0 3 * * *",
  hooks: {
    failed:  ["./notify-me.sh"],
    success: ["curl -fsS https://hc-ping.example/abc"],
  },
}
```

| 項目 | 規則 |
| --- | --- |
| 允許的 phase | `start` / `success` / `failed` / `skipped` / `end` / `restarting` / `errored`; 其他是 load error |
| 執行 | `executor.BuildCommand` 同一路徑 (`bash -c`, task 的 `cwd`, `BaseEnv` + `env`); 不進 registry, 不受監管 |
| 輸入 | stdin = `Event` JSON; env `PM2_HOOK_PHASE`, `PM2_HOOK_TASK`, `PM2_HOOK_RUN_ID`, `PM2_HOOK_STATUS` |
| 逾時 | 30 s, 逾時 SIGKILL 整個 process group |
| 輸出 | 附加到 task 自己的 `.err` log, 每行前綴 `[hook:<phase>]` |
| 防迴圈 | hook 內呼叫 `pm2 task restart` 時沿用既有的 workflow chain 守衛; v1 不另設深度限制 |
| 安全 | hook 指令與 `script` 來自同一份 ecosystem file, 信任邊界不變 |

`hooks` 是 `AppConfig` / `workflow.Config` 的欄位, 隨 `dump.json` / `workflows/dump.json` 保存;
wizard 的 `renderedApp` / `renderedWorkflow` 逐欄投影時補上它.

## 4. Metrics

### 4.1 傳輸

- 用 gosdk `metric.InitMeterProvider` + `metric.Meter("pm2")` (OTLP HTTP, 10 s periodic reader).
- endpoint 讀 gosdk 既有 key `OTLP_METRIC_URL`; liva 與 Mac 都設 `https://victoriametrics.local:8428/opentelemetry/v1/metrics`.
- `OTLP_METRIC_URL` 為空 → `hook/metrics` 不註冊, 其餘行為不變.
- 只有 daemon 送 metric. CLI 指令的 `CobraCMDHook` 維持原狀, 不在本計畫範圍.

### 4.2 共用 label

| label | 值 | 備註 |
| --- | --- | --- |
| `service` | 固定 `pm2` | 標準必填; 不用 OTel `service.name` (會變成 `service_name`) |
| `host` | `os.Hostname()` 去掉 `.local` | 標準未列, 本計畫提案為選填通用 label (見 §7) |
| `task` | 完整 key, subtask 用 full name | |

禁止成為 label: `run_id`, `pid`, `exit_code`, `config_file` 路徑, 錯誤訊息.

### 4.3 Row 1 — Daemon

| metric | 型別 | labels | 來源 phase / 位置 |
| --- | --- | --- | --- |
| `service_build_info` | gauge = 1, 週期送 | `host`, `version`, `commit` | 心跳 (標準) |
| `service_start_time_seconds` | gauge | `host` | `daemon_start` |
| `pm2_daemon_rpc_requests_total` | counter | `host`, `command`, `status` | `network.Handle` |
| `pm2_daemon_rpc_duration_seconds` | histogram | `host`, `command` | `network.Handle` |
| `pm2_daemon_persist_failures_total` | counter | `host`, `target` (`dump` / `journal` / `workflow_dump`) | `autoSave`, runhistory append |
| `pm2_daemon_hooks_total` | counter | `host`, `phase`, `handler`, `status` (`success` / `failure` / `timeout` / `dropped`) | `hook.Bus` |
| `pm2_daemon_resurrected_tasks` | gauge | `host` | `daemon_start` |

`network.Handle` 與 persist 計數不是 phase, 由 `hook/metrics` 暴露的小介面直接呼叫,
避免為了計數擴充 phase 清單.

### 4.4 Row 2 — Task Registry

| metric | 型別 | labels | 來源 |
| --- | --- | --- | --- |
| `pm2_tasks` | observable gauge | `host`, `kind` (`script` / `subtasks`), `status` | 每次收集時 `reg.Snapshot()` + `Engine` 狀態 |
| `pm2_cron_schedules` | observable gauge | `host`, `kind` | 兩個 `cron.Scheduler` 的 entry 數 |
| `pm2_registry_ops_total` | counter | `host`, `op` (`register` / `pause` / `resume` / `delete`) | 操作類 phase |

### 4.5 Row 3 — Task

| metric | 型別 | labels | 來源 phase |
| --- | --- | --- | --- |
| `task_runs_total` | counter | `host`, `task`, `status`, `trigger` | `end` (不含 `cancelled`), `skipped` |
| `task_run_duration_seconds` | histogram, 標準 bucket | `host`, `task` | `end` |
| `task_last_success_timestamp_seconds` | gauge | `host`, `task` | `success`; `registered` 時先設為 daemon 啟動時間 |
| `task_interval_seconds` | gauge | `host`, `task` | `registered`; cron 下兩次觸發的間隔 |
| `task_running` | observable gauge | `host`, `task` | registry / `Engine` 進行中的 run 數 |
| `pm2_task_restarts_total` | counter | `host`, `task` | `restarting` |
| `pm2_task_cpu_ratio` / `pm2_task_memory_bytes` | observable gauge | `host`, `task` | `executor.MetricsCollector` (含子 process) |

`task_*` 只送有 `cron` 的 script task, 含 subtask 的 task 與其 subtask.
常駐 `online` process 不送 `task_runs_total`, 否則 `sre-task` 會出現永遠沒有 run 的 task.
`cancelled` 不在標準 `status` 值域, 不計入 `task_runs_total`.

## 5. Dashboard

- 檔案: `config/dashboard/pm2/overview.json`, uid `pm2-overview`, title `pm2 · Overview`, tags `["pm2", "task"]`.
- 推送: `package.json` 加 `"run:grafana-dashboards": "inf grafana push"`.
- 變數: `$host`, `$task` (`includeAll`, `multi`, `allValue: ".+"`); 查詢寫死 `service="pm2"`.
- 與格式規範的差異: 規範是兩個 row, 本圖三個 row (依需求). 版本 / 存活 / 重啟仍由 `service-metadata` 擁有.

| row | 標題 | panels |
| --- | --- | --- |
| 1 | `常駐程式 (Daemon)` | 各 host 存活 (state timeline), RPC rate + 錯誤率, RPC p95, persist / hook 失敗數 (stat, 非 0 標紅) |
| 2 | `任務註冊表 (Task Registry)` | 各 status 數量 (stacked bars), `errored` / `paused` 數 (stat), cron 排程數 vs cron task 數, 操作時間軸 |
| 3 | `任務執行 (Task)` | 失敗 Top N (table), 距上次成功 / 週期 (bargauge, >2 紅), duration p95, 自動重啟數, CPU / memory Top N; link `/d/sre-task?var-service=pm2` |

## 6. 告警 (Alerts)

路徑沿用 inf-grafana `alerts.md`, 不另建 contact point:

```text
VictoriaMetrics ──> Grafana-managed rule ──┐
                                           ├──> alertmanager.local:9093 ──> Slack #grafana
pm2 hook/alertmanager (每次 run 失敗) ─────┘     (分群 alertname+service, 去重, 靜音)
```

兩個來源分工: `rule` 看`狀態` (一段時間的趨勢, 沒發生的事), `hook` 看`事件` (這一次 run 失敗, 帶 log).
都進 Alertmanager, 所以分群, 靜音, Slack 格式只有一套 (§6.4 的直送除外).

### 6.1 共用 SRE 規則 (不必新增, 送 metric 即生效)

| rule | 對 pm2 的意義 | 需要的調整 |
| --- | --- | --- |
| `ServiceDown` | 某台 host 的 daemon 停了 (心跳 `service_build_info` 停送) | 聚合加 `host`: 否則兩台 host 只要一台活著就不會告警 |
| `ServiceRestarting` | daemon 1h 內重啟 > 3 次 (launchd / systemd 一直拉起) | 同上 |
| `TaskMissedRun` | cron task 超過 2 個週期沒有成功 | `by (service, task)` 改 `by (service, host, task)` |
| `TaskFailing` | 1h 內有失敗且沒有任何成功 | 同上 |
| `TaskOverlap` | 同一 task 同時跑 > 1 個 | 同上 |

`host` 是選填 label: 沒送 `host` 的 service 在 `by (..., host)` 下落在空值那一組, 行為與現在相同.
所以這是改共用規則, 不是替 pm2 複製一份.

### 6.2 pm2 專屬規則

放 inf `pkg/grafana/config/provisioning/alerting/pm2-rules.yaml`, group `pm2`, folder `pm2`,
格式與 annotations 同 `sre-rules.yaml` (`summary`, `description`, `dashboard_url`, `__dashboardUid__=pm2-overview`).

| rule | 條件 | for | severity | 為什麼 |
| --- | --- | --- | --- | --- |
| `PM2TaskErrored` | `max by (service, host) (pm2_tasks{status="errored"}) > 0` | 5m | critical | 常駐 process 重啟次數用完, 已經不會自己恢復 |
| `PM2TaskCrashLoop` | `sum by (service, host, task) (increase(pm2_task_restarts_total[15m])) > 3` | 0s | warning | 還沒到 `errored`, 但正在反覆崩潰 |
| `PM2PersistFailing` | `sum by (service, host, target) (increase(pm2_daemon_persist_failures_total[15m])) > 0` | 0s | warning | dump 寫不進去: daemon 下次重啟會回放舊狀態 |
| `PM2HookFailing` | `sum by (service, host, handler) (increase(pm2_daemon_hooks_total{status!="success"}[15m])) > 0` | 15m | warning | 告警或 metric 的出口本身壞了; 含 `dropped` |

`PM2HookFailing` 的 `hook/alertmanager` 失敗時, 這條規則是唯一的備援通道 (走 VM, 不經 pm2).

### 6.3 `hook/alertmanager`: 事件型告警

| 項目 | 規則 |
| --- | --- |
| 訂閱 | `failed` (發出), `success` (解除) |
| API | `POST https://alertmanager.local:9093/api/v2/alerts`, 設定 key `ALERTMANAGER_URL` (扁平); 空值 = 不註冊 |
| labels | `alertname=PM2TaskFailed`, `service=pm2`, `host`, `task`, `severity=warning`, `reason` |
| annotations | `summary`, `description` (exit code, duration, 最後 10 行 log), `dashboard_url=/d/pm2-overview?var-task=<task>` |
| 解除 | 同一 task 下一次 `success` 送同一組 labels, `endsAt=now`; 沒有成功則 `endsAt` = 發出後 24h 自動過期 |
| 重送 | 每次 `failed` 都送; Alertmanager 依 labels 去重, 同一 task 連續失敗只會是一則 Slack (直到 `repeat_interval`) |
| 失敗 | best-effort, 計入 `pm2_daemon_hooks_total{handler="alertmanager"}` → `PM2HookFailing` |

`TaskFailing` (規則) 與 `PM2TaskFailed` (事件) 會同時存在: 前者是 1h 的趨勢,
後者是第一次失敗立刻通知並附 log. 兩者 `alertname` 不同, Alertmanager 各成一群, 不互相吞掉.

### 6.4 Slack 直送暫時保留

`SlackConfig` (bot token, channel, webhook) 與它的失敗通知`不移除`, 只從 `notify.go` 搬成 `hook/slack`,
訊息內容與觸發條件不變. 兩個出口都設定時, 同一次失敗會在 Slack 出現兩則 (pm2 直送一則,
Alertmanager 一則). 要避免時把其中一個的設定留空: `ALERTMANAGER_URL` 空 = 只有直送,
`SlackConfig` 空 = 只有 Alertmanager. 何時移除直送見 §10.

## 7. 工作區標準的連動 (inf-grafana)

1. `metric-naming.md`: 新增選填通用 label `host`, 說明多機器時避免 `by (task)` 合併.
2. `dashboard/active/task.json`: 加 `$host` 變數與 `host=~"$host"` 過濾.
3. `business.md` 目錄: 新增 `pm2` 一列 (業務問題: task 有沒有照排程跑完; 現況: 未送).
4. `sre-rules.yaml`: `sre-overview` 與 `sre-task` 的聚合加 `host` (§6.1); `alerts.md` 目錄與說明同步. (2026-12-01 已改, 待部署)
5. 新增 `pm2-rules.yaml` (§6.2), 並在 `alerts.md` 目錄加 `pm2` group 四列.

## 8. 實作階段 (Phases)

| 階段 | 內容 | 完成條件 |
| --- | --- | --- |
| P1 | `hook/` 套件 + `Bus`; daemon 與 wfengine 在 §2 每個觸發點 `Emit` | 測試: 每個 phase 在對應情境恰好發一次, 順序 `failed` → `end` |
| P2 | `notify.go` 搬成 `hook/slack` (行為不變) + `hook/alertmanager` (§6.3) | `TestEachFailedStageNotifiesLikeATask` 照舊通過; httptest Alertmanager 收到 `PM2TaskFailed` 與成功後的解除 |
| P3 | `hook/metrics` + §4 全部 metric | 本機 VM 查得到 `task_runs_total{service="pm2"}` |
| P4 | `hook/shell` + ecosystem `hooks` 欄位 + 驗證 + wizard 投影 + dump round trip | `failed` hook 收到 stdin JSON; 逾時被 kill; subtask 寫 `hooks` 被拒 |
| P5 | dashboard JSON + push; §7 第 1-3 項 | `/d/pm2-overview` 三個 row 都有資料 |
| P6 | 共用規則加 `host` + `pm2-rules.yaml` (§6.1, §6.2); §7 第 4-5 項 | Grafana 規則清單出現 `pm2` group 四條, 均非 paused |

每階段結束更新 `AGENTS.md` (package map, import 方向, 新的設計決策段) 與 `README.md` 的 ecosystem 欄位表.

## 9. 驗證 (Verification)

| 操作 | 預期 |
| --- | --- |
| `pm2 apply` 一個 `script: "exit 1"` 且 `hooks.failed: ["cat > /tmp/h.json"]` 的 cron task, 觸發一次 | `/tmp/h.json` 的 `phase=failed`, `exit_code=1`, `reason=exit` |
| 讓 cron task 執行時間超過週期 | 下一次觸發發 `skipped`, `task_runs_total{status="skipped"}` +1 |
| `curl -4 -s 'https://victoriametrics.local:8428/api/v1/query?query=task_runs_total{service="pm2"}'` | 有結果, label 含 `host`, `task`, `status` |
| 停掉 VM 後觸發 20 次 run | run 不受影響; 恢復後 counter 連續, `hooks_total{status="dropped"}` 依實際情況增加 |
| `pm2 daemon kill` | 進行中的 run 發出 `end` + `cancelled`, `daemon_stop` 在 exit 前送出 |
| 觸發一次 `exit 1` 的 task | Slack #grafana 收到 `PM2TaskFailed`, 內含 task, host, 最後 10 行 log; 下一次成功後該告警顯示 resolved |
| `curl -4 -s https://alertmanager.local:9093/api/v2/alerts \| jq '.[].labels.alertname'` | 失敗期間含 `PM2TaskFailed` |
| 停掉一台 host 的 daemon 5 分鐘 (另一台保持運作) | `ServiceDown{service="pm2", host="<停掉那台>"}` 觸發 |
| 用 `pkill -9` 反覆殺掉一個常駐 task 直到用完 `max_restarts` | 先 `PM2TaskCrashLoop`, 5 分鐘後 `PM2TaskErrored` |
| 把 `~/.config/pm2/dump.json` 設成唯讀後執行 `pm2 task pause <task>` | `PM2PersistFailing{target="dump"}` 觸發 |

## 10. 待決事項 (Open Questions)

1. `service` label 是否永遠固定為 `pm2`, 或允許 task 以 ecosystem 欄位覆寫成自己所屬的 service
   (讓 vidnote 的 cron 出現在 `service=vidnote` 底下). 本計畫預設固定 `pm2`.
2. 操作類 phase (`registered` / `paused` / ...) 之後是否開放給 shell hook.
3. 全域 hook (對所有 task 生效, 例如統一 healthcheck ping) 要放 `~/.config/pm2/settings.json` 還是另一個檔.
4. 何時移除 pm2 的 Slack 直送 (§6.4), 讓 Alertmanager 成為唯一出口. 2026-12-01 決定先保留.
5. `PM2TaskFailed` 是否要讓 task 以 ecosystem 欄位調整 `severity` (例如付款相關 task 設 `critical`). 本計畫預設一律 `warning`.

## 11. 實作紀錄 (Implementation Notes)

### 11.1 與設計不同之處

| 設計 | 實作 | 理由 |
| --- | --- | --- |
| §4.1 用 gosdk `InitMeterProvider` + `OTLP_METRIC_URL` | pm2 自有的 MeterProvider, flat key `metrics_url` (env `METRICS_URL`) | gosdk 對 `OTLP_METRIC_URL` 設了 localhost 預設值, 空值無法表達「關閉」; 沒有 VM 的 Mac 會每 10 秒推送失敗 |
| §3.1 / §6.4 `notify.go` 搬成 `hook/slack` | `notify.go` 原樣保留, 不是 hook | Slack 決定保留, 搬移只是換位置, 沒有可見差異 |
| §3.3 hook 輸出附加到 task 的 `.err` | 輸出 (最後 4 KiB) 寫進 daemon log | `.err` 由 task 自己的 `logfile.Writer` 負責換日; 兩個 writer 同時寫會互搶 rotation |
| §3.3 `PM2_HOOK_DEPTH` | 不做 | daemon 不讀它; 迴圈靠既有 workflow chain 守衛 |
| §4.3 persist target 含 `workflow_dump` | 只有 `dump` / `journal` | workflow dump 寫失敗會回傳給 RPC, 不是 silent failure |
| §4.5 CPU / memory 含子 process | 只有 task 自己的 PID | daemon 的 `MetricsCollector` 只對 PID 跑 `ps`; 樹狀加總屬於 `sysmon` |
| §4.5 histogram 用標準 bucket | `task_run_duration_seconds` 加上 30 / 60 / 300 / 900 / 1800 / 3600 | cron task 常跑幾分鐘, 上限 10 s 的 bucket 會把它們全算成 `+Inf` |
| AGENTS.md 寫 env prefix `APP` | gosdk 實際無 prefix (`web_host` 讀 `WEB_HOST`) | 實測; AGENTS.md 已更正 |

### 11.2 驗證

| 操作 | 結果 |
| --- | --- |
| `go test -race ./...` | 全數通過 |
| 隔離 HOME 的 daemon + 本機假 OTLP / Alertmanager receiver, 跑一個 `exit 3` 的 cron task | shell hook 收到 `failed` (exit 3, log tail) 與 `end failure`; Alertmanager 收到 `PM2TaskFailed`; OTLP 收到全部 metric 名稱且帶 `host` |
| dashboard 23 條 query 與 4 條 pm2 規則丟給線上 VM | 全部 `status=success` (目前無資料) |
| `inf grafana push --dry-run` | `pm2-overview` → folder `pm2` |
| §9: `dump.json` 設成唯讀後 pause / resume | 兩次 auto-save 失敗, export 出現 `pm2_daemon_persist_failures_total{target="dump"}` |
| §9: metrics receiver 停掉期間觸發 20 次 run | 20 次 run 全進 journal, daemon 照常回應; 匯出失敗只記 1 行 log; receiver 恢復後下一輪 export 照常送達 |
| §9: run 進行中 `pm2 daemon kill` | `end` 的 status 為 `cancelled`; 結束前送出最後一次 export (2 s 內, 早於 10 s 週期) |

`未驗證` (都需要部署或憑證, 留給 §11.3):

- P5 / P6 完成條件: `/d/pm2-overview` 三個 row 有資料, Grafana 列出 `pm2` group 四條未暫停的規則.
- ~~VM 收到 OTLP 後的 series 名稱~~ 已驗證 (2026-12-02, mac-server): 原名保留 (`task_last_success_timestamp_seconds`, `task_running`, `pm2_tasks` ...), histogram 轉成 `_bucket` / `_sum` / `_count`. endpoint 必須是 `https://`; `http://` 會被 VM 的 TLS listener reset. liva 上另有一關: binary 以 `CGO_ENABLED=0` 建置, 純 Go resolver 不走 nss `mdns4_minimal`, `victoriametrics.local` 解析失敗 (`lookup ... on 127.0.0.53:53: server misbehaving`); 需在 liva `/etc/hosts` 補 `192.168.1.200 victoriametrics.local` (同既有的 `mysql.local`).
- `alertmanager_url` 目前無法使用: Alertmanager 只綁 liva 的 `127.0.0.1:9093` (TLS), `alertmanager.local` 在 LAN 與 liva 都解析不到. `PM2TaskFailed` 直推要等 Alertmanager 上 LAN (services.conf + aliases.conf + ports), 在那之前失敗告警只走 Grafana 規則.
- §9 的 Slack 端到端 (`PM2TaskFailed` 出現在 #grafana, 成功後 resolved).
- §9 的 `ServiceDown{host=...}` / `PM2TaskCrashLoop` / `PM2TaskErrored` 實際觸發.

### 11.3 待做 (部署)

1. 推 inf master (含 `sre-rules.yaml` 的 `host` 分組, `pm2-rules.yaml`, `sre-task` 的 `$host`), 讓 liva 的 Grafana 重新載入 provisioning.
2. 每台跑 pm2 的 host: `pm2 config --update metrics_url=https://victoriametrics.local:8428/opentelemetry/v1/metrics`
   與 `alertmanager_url=https://alertmanager.local:9093`, 重裝 binary 後 `pm2 daemon stop && pm2 daemon start`.
3. ~~在 pm2 repo 跑 `pnpm run run:grafana-dashboards` 推 `pm2-overview`.~~ 已完成 (2026-12-02): 先以 inf 的 `run:grafana-folders -- pm2` 建立 folder `pm2`, 再推送; `/d/pm2-overview` 已在 folder `pm2`, 待 metrics_url 設好後才有資料.

