# Zadig AI 助手 Custom Card 设计

本设计以 Zadig 的 `optimize-halman` 分支（`0889f5b85`）为基线。该分支已有 `ai_run`、初始化草稿、普通聊天、AG-UI 订阅和请求幂等。卡片持久化及卡片接口是本设计拟新增的能力。文末记录了对 `zadig-review/agui-card`（`bb2543e9e`）的评审结果。

## 首期范围

- 支持 `form`、`resource_selector`、`actions`、`question`。`report` 和 `chart` 后置，报告继续通过现有 Markdown 展示。
- 保留 `submit`、`prefill`、`navigate` 三种动作。`prefill` 只填入输入框，`navigate` 使用授权后的结构化站内目标，`submit` 启动助手续跑。
- 项目初始化接入服务端结构化补参。用户也可以直接在聊天框用一段文字补齐或修改草稿。
- 实施范围为 Halman 后端。保留飞书 spec 的四个 REST 路径和核心响应字段，业务操作沿用现有确认入口。 [Custom Card 飞书技术方案](https://koderover.feishu.cn/wiki/SOH8wKfTOiq070k62H0c801cnZg)

## 数据库

在 Halman MySQL 中新增两张 InnoDB 表，接入现有的 `CREATE TABLE IF NOT EXISTS` 初始化流程。已有数据库增量建表，沿用 `ai_run` 的结构和历史数据。

| 表 | 字段与约束 |
| --- | --- |
| `ai_ui_card` | 保存卡片 ID、用户、会话、源运行、回答版本、生成来源键、顺序、状态、修订号、创建时间、源运行创建时间和过期时间。`payload` JSON 保存 `schema_version`、类型、标题、字段和动作。`(run_id, answer_version, source_key)` 唯一。按用户、会话和运行顺序建立历史分页索引。 |
| `ai_ui_submission` | 保存提交 ID、卡片 ID、提交时的修订号、动作、校验后的 `values_json`、`continuation_run_id` 和 `current_attempt_run_id`。`card_id` 唯一，一张卡只接受一次提交。重试沿用原提交记录。 |

首次续跑和每次重试各创建一条 `ai_run` 记录，复用其 `(user_id, request_id)` 唯一键和 `request_hash`。请求指纹纳入卡片或提交 ID、操作类型及提交内容。恢复时通过 `current_attempt_run_id` 查询运行状态。提交原值保存在提交表，卡片快照不复制原值。首期表单不采集密码和 Token 原值。

会话删除和历史过期沿用现有清理任务。删除源运行前分批删除相关提交和卡片，保留仍关联活动续跑的记录。卡片的 30 分钟有效期只约束提交，历史读取沿用会话保留期。

## 接口

| 接口 | 请求和响应 |
| --- | --- |
| `GET /api/halman/conversations/:id/cards` | 接收 `limit` 和 `cursor`。`limit` 为 1–50，默认 50。返回 `{items, next_cursor}`，只返回当前用户有权查看的卡片。 |
| `GET /api/halman/runs/:id/cards/:card_id/options` | 接收 `field_id`、`query`、`cursor`、JSON 编码的 `parent_values`。返回 `{items, next_cursor}`，每项含 `label`、`value`、`resource`。提交单选值时传 `resource` 对象，多选传对象数组。级联父字段必须单选。 |
| `POST /api/halman/runs/:id/cards/:card_id/submissions` | 接收 `{request_id, revision, action_id, values}`。返回 `card`、`submission_id`、`continuation_run_id`、`current_attempt_run_id`。同一请求重发时复用已有提交，复用请求 ID 且内容改变时返回冲突。 |
| `POST /api/halman/runs/:id/cards/:card_id/submissions/:submission_id/retry` | 接收 `{request_id}`，响应字段同提交。当前尝试须为 `interrupted`，且没有更新的工作接管该任务。新重试用新请求 ID，同一次重试因超时重发时复用原请求 ID。 |

候选查询、提交和重试均按当前登录态校验适用的资源权限。提交和重试沿用 Halman 错误格式。卡片已过期、修订号过时或并发提交输给另一请求时，返回已有的冲突错误。仅全选填的提问卡允许 `skip`，跳过时传空的 `values`。

## 卡片状态和恢复

1. 卡片先持久化，再推送 `CUSTOM halman.ui_card`。展示卡为 `display`。可提交卡先为 `preparing`，源运行结束为 `awaiting_input` 时在同一事务变为 `pending`；源运行结束为其他状态时变为 `superseded`。只读重新回答和待操作确认期间不创建待填写卡。
2. 提交在现有 `BeginRun` 事务中锁定会话、源运行和卡片，校验归属、修订号、有效期和任务是否已被接管，再创建续跑、写入提交并将卡置为 `submitted`。事务失败时整体回滚。
3. `GET /api/halman/runs/:id` 与 `STATE_SNAPSHOT.snapshot.run.cards` 返回该源运行当前有权查看的完整卡片集合，空集合也显式返回。单条事件和历史分页按卡片 ID、修订号合并，完整快照更新对应运行的可见集合。
4. 原卡保持 `submitted`，`submission.current_attempt_status` 表示续跑状态。接收端可以用 `current_attempt_run_id` 关联运行事件，重连时可以刷新源运行快照。重连只恢复读取，显式调用重试接口才启动新尝试。

## 文字补参和草稿续接

- 复用 `POST /api/halman/conversations/:id/runs`。新增可选的 `forwardedProps.card_reply: {card_id, revision}`，供以后前端在发送文字时关联屏幕上的待填卡。旧客户端仍可直接发普通消息，后端处理消息时识别当前待填卡。
- 已绑定的文字回复与卡片提交在同一事务规则下竞争该卡。文字被受理后，旧卡变为 `superseded`。用户明确开始新任务时，保留原草稿，新任务的内容不得写入原草稿。
- 项目初始化从已保存的草稿生成稳定的补参字段。卡片答案由服务端映射为草稿补丁，文字回复由模型提取改动，再走同一套字段、业务和资源校验。只合并明确的值，缺项和同名资源有歧义时只追问剩余部分。
- 区分不创建环境与只创建环境不部署服务。前者使用 `skip_environment=true`，后者在提交环境配置时显式传 `environment.services=[]`。参数齐全后仍走现有操作确认。

## 验收

- 在已有 Halman 数据库上增量建表，验证旧会话、个人模型偏好和已有操作确认仍可用。
- 验证四种卡片、三种动作、级联资源选择、跨用户隔离、权限撤销、过期及刷新后恢复原卡和续跑状态。
- 验证相同请求重发、改变内容后复用请求 ID、两个标签页同时提交、文字与卡片同时续跑、响应丢失后重发及中断后显式重试。同一张卡只能产生一条有效续跑链。
- 验证长文本一次补多项、部分补齐、修正已有值、同名资源追问及明确开始新任务。核对草稿和确认清单，验证业务写入仍须用户确认。

## 待处理的评审问题

以下条目来自对 `zadig-review/agui-card` 的静态对比。涉及设计基线的建议保留为待评估项。

- [ ] **明确请求对应的运行和原卡当前运行。** 若 R2 的响应丢失，随后另一个标签页启动了 R3，重发 R2 时需要区分 R2 已受理与当前应订阅 R3。评估是否增量返回稳定的 `attempt_run_id`，并继续用 `current_attempt_run_id` 表示当前尝试。
- [ ] **补齐多标签页的过时检测。** Demo 的请求指纹没有单独纳入卡片操作，重试分支也只检查上一次尝试是否中断。移植时验证基线中的指纹及任务接管校验。另行评估重试是否增量接收 `expected_attempt_run_id`，以及如何处理未携带 `card_reply` 的旧客户端请求。
- [ ] **明确草稿补丁的空值语义。** 评估逐字段保留用户明确给出的 `false`、`0` 和空列表，并保留未提及的值。重点测试把已有部署选择改为「只建环境，不部署服务」。
- [ ] **核对消息页兼容性。** Demo 的消息历史响应包含顶层 `cards`。确认前端是否依赖它，以及是否应在基线接口之外一并保留。验证完整快照返回空集合时能清除缓存，分页结果缺卡时不会清除其他页的卡。
- [ ] **将 Demo 移植风险纳入联调。** 核对卡片历史分页统一为 1–50、资源级联父选项改变后清除旧子选项、必填题不提供跳过、提交值不会复制到卡片快照，并验证移植保留当前分支的模型和个人偏好接口。

MySQL 并发、AG-UI 断线恢复和前端联调仍待验证。
