# Gitee 私有化部署版接入

## 配置约定

系统级和项目级代码源使用独立类型 `gitee-private`，需要 Zadig Enterprise。前端沿用代码源创建、编辑和校验接口及其加密流程。以下为解密后的业务字段示例，省略通用字段。

```json
{
  "type": "gitee-private",
  "address": "https://git.example.org",
  "auth_type": "PrivateAccessToken",
  "private_access_token": "<PAT>",
  "enterprise": "tenant-uuid",
  "enable_proxy": false
}
```

- 填写实例根地址，推荐 HTTPS。服务端追加 `/api/v8` 并发送 `Private-Token`。可选的 `enterprise` 使用租户 UUID，留空时省略该请求头。编辑时同地址留空令牌沿用旧值，换地址需重新输入。无需 OAuth 授权。
- 连接校验读取代码组。任务还需要仓库读取权限，自动管理 Webhook 和回写 PR 评论需要相应写权限。
- 命名空间只展示代码组。保存完整路径，例如 `team/backend`，仓库名使用路径末段，例如 `demo`。PR 编号使用仓库内的 IID。
- 执行端沿用 Git HTTPS 用户名 `oauth2` 和 PAT 密码。部署时同步升级 Aslan、SystemConfig、Jobexecutor、Reaper 和使用中的 Agent。

## Webhook

自动注册到 `/api/aslan/webhook?codehostID=123`。反向代理需保留查询参数和 Gitee 事件、令牌请求头。回调令牌按代码源 ID 派生，不能用 PAT 代替。普通版仍走原路由。

| 通知 | 处理 |
| --- | --- |
| 分支 Push、创建 Tag | 按各自规则匹配 |
| PR open、update_source_branch | PR 处于 open 时匹配 |
| PR update（含源分支重复通知、目标分支变动）、关闭、合并 | 忽略 |

工作流与测试任务按代码源、仓库、事件、投递 UUID 和规则在 Redis 去重 24 小时。创建失败时释放该规则的占位。不同 UUID 的投递独立处理。Push 和 PR 同时订阅时仍可分别触发。

## 现场验收

1. 分别使用企业版和非企业版验证创建、编辑和连接校验。测试无效 PAT、错误租户、代理及同地址令牌轮换。
2. 选择两个代码组下的同名私有仓库，核对分支、Tag、PR、YAML 和 Helm 文件。分别在容器和主机执行端拉取，核对提交与子模块，并检查日志脱敏。
3. 单独启用 PR 规则。创建 PR、追加源分支提交应各触发一次。编辑标题、推进目标分支、合并和关闭应均不触发 PR 规则。核对 PR 评论创建和更新。
4. 回放同一 UUID，核对无重复任务。修改 codehostID 或令牌应拒绝。验证 Push 路径过滤、创建 Tag、删除规则、密钥轮换和普通版回归。
5. 核对部署版本的 Git HTTPS 用户名、PR 引用格式（默认 refs/pull/<IID>/head）、API 分页及事件订阅字段。手动选择 PR 的提交信息以提交时间取最新，需核对变基和非线性历史。
