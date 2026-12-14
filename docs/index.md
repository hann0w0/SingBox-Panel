# 介绍

<img class="wordmark light-only" src="./assets/readme-header.svg" alt="SingBox Panel">
<img class="wordmark dark-only" src="./assets/readme-header-dark.svg" alt="SingBox Panel">

## 什么是 SingBox Panel？

SingBox Panel 是一个面向官方 [sing-box](https://sing-box.sagernet.org/zh/) 的多节点管理面板。你可以在浏览器里管理多台服务器的配置、用户和订阅，查看每个节点和用户的流量。

## 主控和节点如何协作？

主控保存配置和用户数据。每台节点上的 Agent 主动连接主控，接收配置、管理 sing-box 服务并上报流量统计。客户端直接连接节点，代理流量由节点上的 sing-box 处理。

## 安装前需要准备什么？

- 一台运行 Linux 的服务器，支持 `amd64` 或 `arm64` 架构。
- 一个解析到主控服务器的域名。
- 支持 WebSocket 的 HTTPS 反向代理，配置时需覆盖 `X-Real-IP` 请求头。

## 选择安装方式

使用 systemd 管理服务的主机可以选择[原生安装](./install.md)。已有容器环境的主机可以使用 [Docker 或 Docker Compose](./docker.md) 部署主控。

登录面板后，按[接入节点](./install.md#接入节点)中的步骤添加第一台服务器。如果节点已有配置，可以先了解[导入后面板如何处理配置](./config-overlays.md)。
