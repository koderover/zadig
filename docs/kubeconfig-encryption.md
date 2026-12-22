# 直连集群 kubeconfig 加密

Aslan 启动时扫描 MongoDB 的 `k8s_cluster.kube_config`，用独立的 AES-256-GCM 密钥加密非空明文，并验证已有密文。认证数据包含集群 ID，请保留 MongoDB 文档的原始 ID。新增和更新集群时同样加密该字段。密钥不可用、密文损坏或验证失败会阻止迁移和启动。

## 部署前准备

在已创建的 Zadig 命名空间中首次生成一次密钥。下面以 `zadig` 为例。恢复数据库或重新安装时，应从受控备份恢复对应的 Secret。不要重新生成密钥，也不要使用业务 AES 密钥。

```bash
set -eo pipefail
openssl rand -base64 32 | kubectl -n zadig create secret generic zadig-kubeconfig-key --from-file=key=/dev/stdin
```

- 将 Secret 独立安全备份，限制读取权限。文件 `/etc/zadig/kubeconfig/key` 内容是 32 字节随机密钥的 Base64 文本。
- 在维护窗口暂停工作流和集群配置变更，停掉旧 Aslan 副本，备份数据库，再同时更新 Aslan 镜像和挂载配置。避免新旧版本同时读写。迁移中断后使用原密钥重新启动即可继续。
- 若回滚到不支持密文的旧版本，需要先停止新版本并恢复迁移前的数据库备份。先评估备份时间点以后的写入，避免覆盖新数据。
- 检查直连集群的任务命名空间是否允许 Aslan 创建 Secret。验证集群连通性、编辑保存和工作流执行。代理模式无需该任务 Secret。

## 手动更新 Aslan Deployment

将以下字段合并到现有 Pod 模板中，保留其他卷、挂载和容器。按实际容器名称调整 `aslan`。后续 Helm 升级需保留此挂载。

```yaml
spec:
  template:
    spec:
      volumes:
        - name: kubeconfig-key
          secret:
            secretName: zadig-kubeconfig-key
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

## 验证与权限边界

在 Aslan 对应数据库中只统计未迁移记录，避免输出凭据。预期为 0。

```javascript
db.k8s_cluster.countDocuments({
  kube_config: { $type: "string", $ne: "", $not: /^ENC\(kubeconfig:v1:/ }
})
```

直连任务的 Job 只引用随机命名的 Secret。初始化容器将文件复制到内存卷，任务仍能读取 /root/.kube/config。Job 被删除后 Kubernetes 通过 ownerReferences 回收 Secret。限制任务脚本、Pod 执行权限和 Secret 访问权限。已有 Job、审计日志、旧备份以及已泄漏的凭据不受此次迁移保护，需单独清理或轮换。
