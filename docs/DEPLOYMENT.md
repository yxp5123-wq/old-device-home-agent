# 构建与设备适配

把仓库给 AI 帮你部署时，让它先看[给 AI 的部署说明](AI-SETUP.md)。[设计与环境配置](ARCHITECTURE.md)说明语音服务、PicoClaw、设备工具和技能如何配合。

## 先在 Linux 验证

工具需要 Git、Bash 和 Go 1.25.11 或兼容版本。运行：

```bash
./scripts/check.sh
./scripts/build.sh linux-armv7
```

`check.sh` 验证现有 Go 模块。构建脚本获取固定版本的上游 PicoClaw，应用 [本项目的补丁](../patches/picoclaw-0.3.1-sharp.patch)，交叉编译到 `build/linux-armv7/`。可用目标还有 `linux-amd64` 和 `linux-arm64`。首次构建需要访问 GitHub 和 Go 模块仓库。可用 `GO_COMMAND` 指定本机 Go 绝对路径，`BUILD_DIR` 指定输出目录。构建机访问 GitHub 不稳定时，可以从已经核对的上游 `v0.3.1` checkout 用 `git archive --format=tar v0.3.1 > picoclaw-v0.3.1.tar` 生成输入，再设置 `PICOCLAW_SOURCE_ARCHIVE`。模块依赖仍需本机缓存或可用代理。

## 夏普 SBM303SH

先查机型、安卓 API、CPU 架构、音频工作模式及设备操作权限。本项目的 Sharp 实现使用 ARMv7 和 Android API 17。自带红外的能力应按机型核对。

- `runtime/voice` 提供语音链路与 PicoClaw 连接。Sharp 安装路径使用 `/data/zsk-smart-speaker`。语音服务读取 [本机配置样例](../examples/sharp/voice.example.json)，以专用 UID 9999 运行。设备的安卓应用 UID 和本机鉴权值由使用者配置。模型服务密钥由标准输入读入。
- 从 [PicoClaw 本机配置样例](../examples/sharp/picoclaw.example.json) 起步。把网关和模型转发的占位值换成语音配置中的同一个本机鉴权值。PicoClaw 的 `channel_list` 需启用 `pico` 通道。Sharp 语音桥连接 `ws://127.0.0.1:18794/pico/ws`，本机模型转发使用 `127.0.0.1:18795`。参考上游 [PicoClaw v0.3.1](https://github.com/sipeed/picoclaw/tree/v0.3.1) 的配置与初始化说明。把 [示例工作区](../examples/workspace/) 放到你设定的 PicoClaw 工作区，按现场信息填写设备。
- `runtime/tv` 是本机的电视 MCP 服务。Sharp 版本读取已授权、已登记的电视信息，绑定回环地址。仅在已有权限的设备上配置 ADB，并将设备能力对应到工作区里的技能。电视端桥接源代码位于 `apps/tv-bridge`，依赖相应电视固件和已授权的设备接口。
- `apps` 提供安卓配套客户端源码。APK 打包需要 Android SDK Build Tools、Java 工具链及自用签名材料。唤醒应用还需要适配目标架构的 PocketSphinx JNI 库、唤醒模型和设备声学资源。天气看板的天气图标和公用根证书位于 `apps/weather-dashboard/assets`。其经纬度为示例，请按自己的地区调整 `Weather.java`。需要原生功能时，可按目标机型和架构自行构建 APK。

## 语音回执和 NAS 示例

[PicoClaw 样例配置](../examples/sharp/picoclaw.example.json) 会启动 `sharp-voice receipt-hook`。如果二进制装在其他目录，将 `hooks.processes.sharp_voice_receipt.command` 的首项改成实际绝对路径。启动本机电视 MCP 后，用 `sharp-tv-mcp register` 将它登记为 `sharp_tv`。从独立语音查询和 HDMI 切换验证起，检查查询后仍能继续对话、切换后播完回待唤醒。接着测试电视开关机，核对首句回执与实际状态确认是两个阶段。

Windows NAS 可从 [配置、示例程序及网页状态接法](../examples/nas/) 起步。接入之前先核对 SSH 主机身份、正常关机权限和 Wake-on-LAN，再分开验证局域网状态读取与电源操作。

## 接入另一台手机或平板

先用已有源码构建适合该设备架构的二进制。确认录音、播报及常亮用法后，再按设备的权限接入红外、灯光、传感器或摄像头。测试从读取设备状态开始，然后用一条明确的操作指令核对实际回执。

旧机的系统版本和硬件各不相同。当前发布版以可检查的源码和验证证据供大家适配，也欢迎提交可重现的安装流程。
