# 直连集群 kubeconfig 加密

Aslan 启动时扫描 MongoDB 的 `k8s_cluster.kube_config`，用独立的 AES-256-GCM 密钥加密非空明文，并验证已有密文。认证数据包含集群 ID，请保留 MongoDB 文档的原始 ID。新增和更新集群时同样加密该字段。密钥按进程加载一次。修复密钥挂载后需要重启全部 Aslan 副本。

## 部署前准备

在已创建的 Zadig 命名空间中首次生成一次密钥。下面以 `zadig` 为例。恢复数据库或重新安装时，应从受控备份恢复对应的 Secret。不要重新生成密钥，也不要使用业务 AES 密钥。

```bash
set -eo pipefail
openssl rand -base64 32 | kubectl -n zadig create secret generic zadig-runtime-key --from-file=key=/dev/stdin
```

- 将 Secret 独立安全备份，限制读取权限。文件 `/etc/zadig/kubeconfig/key` 内容是 32 字节随机密钥的 Base64 文本。
- 在维护窗口暂停工作流和集群配置变更，停掉旧 Aslan 副本，备份数据库，再同时更新 Aslan 镜像和挂载配置。避免新旧版本同时读写。迁移中断后使用原密钥重新启动即可继续。
- 若回滚到不支持密文的旧版本，需要先停止新版本并恢复迁移前的数据库备份。先评估备份时间点以后的写入，避免覆盖新数据。
- 检查直连集群的任务命名空间是否允许 Aslan 创建 Secret 以及创建、PATCH、删除 Job。验证集群连通性、编辑保存和工作流执行。代理模式无需该任务 Secret。

## 手动更新 Aslan Deployment

将以下字段合并到现有 Pod 模板中，保留其他卷、挂载和容器。按实际容器名称调整 `aslan`。后续 Helm 升级需保留此挂载。

```yaml
spec:
  template:
    spec:
      volumes:
        - name: kubeconfig-key
          secret:
            secretName: zadig-runtime-key
            items:
              - key: key
                path: key
      containers:
        - name: aslan
          volumeMounts:
            - name: kubeconfig-key
              mountPath: /etc/zadig/kubeconfig
              readOnly: true
```

## 迁移与恢复

- 首次启动时先检查所有已有密文。校验通过后，Aslan 在 MongoDB 的 `kubeconfig_key_check` 集合中通过原子 upsert 保存一条加密校验值，防止首次启动的多个副本使用不同密钥。该集合不存储密钥，需要随 `k8s_cluster` 一起备份和恢复。启动账号需具备相应读写权限。
- 只有全量校验通过才会迁移明文。迁移比较原始字段再更新，发生冲突或中断可重试。迁移失败最多尝试三次，其他服务继续启动。**Aslan 启动成功不代表迁移完成**，检查迁移日志及下方统计。
- 密钥缺失、校验值不匹配或迁移未完成时，该副本禁止写入新凭据。恢复正确密钥后重启。不要删除密钥校验记录来绕过验证。
- 如果仅个别记录损坏且数据库校验值证实当前密钥正确，仍可更新凭据以修复损坏记录。列表中损坏的配置为空，详情和依赖该凭据的操作会报错。按日志中的集群 ID 重新提交有效配置后重启以完成迁移。首次部署还没有校验记录时，需要先从可信备份恢复损坏数据。
- 直连任务先以并行度 0 创建 Job，创建归属该 Job 的 Secret 后再将并行度改为 1。创建或启动失败时尝试删除对应 UID 的 Job。若进程中断，Job 的活动期限和 TTL 负责兜底清理。代理任务不执行此流程。

## 验证与权限边界

在 Aslan 对应数据库中只统计未迁移记录，避免输出凭据。预期为 0。

```javascript
db.k8s_cluster.countDocuments({
  kube_config: { $type: "string", $ne: "", $not: /^ENC\(kubeconfig:v1:/ }
})
```

直连任务的 Job 只引用随机命名的 Secret。初始化容器将文件复制到内存卷，任务仍能读取 /root/.kube/config。Job 被删除后 Kubernetes 通过 ownerReferences 回收 Secret。限制任务脚本、Pod 执行权限和 Secret 访问权限。已有 Job、审计日志、旧备份以及已泄漏的凭据不受此次迁移保护，需单独清理或轮换。
