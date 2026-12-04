# 足球滚球（In-Play）接入说明

核对日期 2026-12-04（上海时区）。首版只覆盖平台已收录赛事的两个全场玩法：**90 分钟胜平负** 与 **全场大小 2.5 球**。两者都包含伤停补时，加时和点球不计入。

## 1. 字段映射（阶段 1）

数据源为 API-Football `GET /odds/live`。一次请求返回所有进行中的比赛，请求量与比赛数和在线人数无关。离线回放样本见 `backend/internal/scheduler/testdata/odds_live_20261204.json`（2026-12-04 生产服务器采样，裁剪为 bet 59/36）。

| 上游字段 | 站内字段 | 实测 | 说明 |
| --- | --- | --- | --- |
| `fixture.id` | `sports_matches.source_match_id`（`source='api-football'`） | 有值 | 当次采样的 10 场里有 7 场已在站内收录。不收录新赛事 |
| `fixture.status.long` | `live_period`（1H/HT/2H/ET/BT/P/SUSP/INT/FT） | 有值（First Half、Second Half） | 该接口没有 short 状态，按 long 文本映射。HT、ET、P 只能靠回放验证 |
| `fixture.status.elapsed` | `live_elapsed` | 有值（可大于 90，例如 91） | 只用于展示和成交快照 |
| `teams.home/away.goals` | `home_score/away_score` | 有值 | 当前总比分 |
| `status.blocked / stopped / finished` | `live_feed_state` 2/3/4 | blocked=true 实测出现过 | blocked/stopped 时暂停整场，finished 时封盘 |
| `update` | `live_quote_updated_at` | 有值（RFC3339 UTC） | 用于排序；早于已存时间的旧包一律忽略 |
| 本地接收时间 | `live_quote_received_at` | — | 只在拿到完整快照时更新，用于判断新鲜度 |
| bet **59** `Fulltime Result` 的 Home/Draw/Away | 盘口 `LIVE_MATCH_RESULT`，选项 HOME_WIN/DRAW/AWAY_WIN | 有值 | 91 分钟 1:1 时平局赔率 1.125，可确认是 90 分钟口径 |
| bet **36** `Over/Under Line` 中 `handicap == 2.5` 的 Over/Under | 盘口 `LIVE_TOTAL_GOALS`，选项 OVER_2_5/UNDER_2_5 | 部分比赛有 | 按全场总进球计算，已进的球也算（1:1 时大 2.5 赔率 5.9）。2、2.25、3.25 等亚洲盘不映射 |
| `values[].suspended` | `sports_market_options.status=2` | 有值 | 单项暂停，页面仍显示 |
| `values[].main` | 2.5 出现多条时取 main=true 的那条 | 有值 | 仍无法确定唯一一条时隐藏该盘 |

只能用回放验证的场景：中场、加时、点球、比赛中断、终场后仍返回报价、撤线、上游 429 以及延迟到达的旧包。这些都已写成集成测试。

首版可展示的盘口：凡是上游给出 59 的比赛，都有全场胜平负；只有上游恰好给出 2.5 盘线时才展示大小 2.5，否则只隐藏这一盘。

## 2. 数据模型（迁移 0056）

- `sports_markets.phase`：`prematch` 或 `live`。赛前同步、对账和清理任务只处理 `prematch`，也只处理未开赛（`NS`）的比赛。
- `sports_market_options.quote_version`：价格或状态变化时加 1，价格不变时保持原值。选项状态 1 表示开放，2 表示暂停，0 表示撤线。
- `sports_bet_items`：记录 `phase`、`quote_version`、`match_score`、`match_elapsed`，作为成交快照。
- `sports_matches.regular_home/away_score`、`result_status`（0 待定，1 确认，2 待人工核对）。

## 3. 开放条件（服务端判定）

以下条件全部满足时才可下注：滚球投注开关已打开；比赛未结算；`live_period` 为 1H、HT 或 2H；`live_feed_state=1`；距上次完整快照不超过 `STALE_AFTER`；盘口有效；选项 `status=1`。下注请求必须带上 `quote_version`，并与当前值一致，否则返回 1013 并附上最新报价。暂停、数据过期、整场被暂停时返回 1014，其他关闭情况返回 1005。下单事务内会重新做一遍上述检查。没有带版本号的旧客户端不能按滚球价成交。被拒绝时不会冻结资金。

## 4. 结算规则

- 终场后按 `score.fulltime`（90 分钟）结算，赛前和滚球的胜平负与大小球都按这个比分。状态为 `FT` 而缺 fulltime 时用 goals，因为常规时间结束即终场。
- 状态为 AET/PEN 且没有 fulltime 时，`result_status=2`，不结算。系统在 7 天内继续追踪；也可以在后台人工录入选项结果后再触发结算。
- PST/CANC/ABD/AWD/WO（延期、取消、腰斩、判负、弃权）：所有订单全额退款，与现有规则一致。
- 赛果更正：比赛进入结算后不再自动改结果，需要人工处理。结算可以重复执行，不会重复记账（已有测试覆盖）。

## 5. 开关与部署

| 环境变量 | 服务 | 默认 | 作用 |
| --- | --- | --- | --- |
| `V2_SPORTS_INPLAY_SYNC` | scheduler | 0 | 采集 `/odds/live` |
| `V2_SPORTS_INPLAY_INTERVAL` | scheduler | 30s | 采集间隔，最小 5s；出错后指数退避，最长 5 分钟；多副本共用 Redis 锁 |
| `V2_SPORTS_INPLAY_DISPLAY` | api | 0 | 已开赛的比赛展示滚球盘 |
| `V2_SPORTS_INPLAY_BETTING` | api | 0 | 允许滚球下注 |
| `V2_SPORTS_INPLAY_STALE_AFTER` | api | 90s | 报价新鲜度阈值 |

额度：30 秒间隔全天约 2,880 次（Pro 套餐每天 7,500 次）。成功日志每 10 分钟写一次 `sports_sync_logs`（`sync_type='inplay'`），失败每次都记。前端页面只在可见时轮询，滚球页 10 秒一次，其他页 60 秒一次，读取的都是服务端的同一份快照。

回退：关闭 DISPLAY/BETTING 后重启 api，关闭 SYNC 后重启 scheduler。已有数据、终场追踪和订单都不受影响。不要使用会删除数据卷的 compose 操作。
