# 原生安装

主控支持 Linux `amd64` / `arm64`，需配合域名与 HTTPS 反向代理访问（支持 WebSocket 并覆盖 `X-Real-IP`）。

## 安装主控

适用于 `systemd` 主机。执行安装脚本并按提示完成配置：

```bash
curl -fsSL https://github.com/hann0w0/SingBox-Panel/releases/latest/download/install.sh | sudo bash
```

默认监听 `127.0.0.1:32334`，数据保存在 `/opt/singbox-panel`。

## 访问面板

将域名指向主控服务器，按[反向代理示例](./docker.md#https-与-websocket-反向代理)配置 HTTPS。用浏览器打开面板域名，使用安装时设置的管理员账号登录。

## 接入节点

Binary 与 Docker 主控均按以下步骤接入节点（支持 `systemd` 与 Alpine `OpenRC`）：

1. 在面板中创建服务器。
2. 复制服务器详情页生成的 Agent 安装命令。
3. 在目标 VPS 执行该命令。
