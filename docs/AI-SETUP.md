# 给 AI 的部署说明

把这一页的地址发给你的 AI 助手，再告诉它手边有哪些设备。下面的请求可以直接复制。

> 帮我在自己的安卓设备上配置[旧机新家](https://github.com/yxp5123-wq/old-device-home-agent)。请读完整的 AI 部署说明。我的设备型号是「填型号」，想先试「对话 / 看板 / 语音 / 家电控制」。我可以提供 Linux 构建机和可用的设备连接。请先核对设备能力，做适合这台设备的构建和配置，最后告诉我哪些功能实际验证通过。

## 先认识手边的设备

填写机型、安卓版本、API、CPU 架构、可见内存、剩余空间、录音和播报能力。确认构建机器和已经可用的设备连接。以下是有授权 ADB 的设备可以使用的只读检查，按系统支持情况选用。

```sh
adb shell getprop ro.product.model
adb shell getprop ro.build.version.release
adb shell getprop ro.build.version.sdk
adb shell getprop ro.product.cpu.abi
adb shell cat /proc/meminfo
```

已有 SSH 连接的旧设备也可以用同样的系统属性与内存文件核对。按[两台实机记录](DEVICE-NOTES.md)选择能做的事。

## 选择一条能验证的路线

| 设备或目标 | 建议起步方式 |
| --- | --- |
| 没有手机，先想看看源码能不能跑 | 在 Linux 运行下面的检查及构建命令 |
| Sharp SBM303SH，Android 4.2.2，ARMv7 | 用本仓库的 PicoClaw 补丁、Sharp 语音配置和示例工作区，按[设备适配说明](DEPLOYMENT.md)配置语音和已登记的设备 |
| Motorola Defy+ MB526，Android 2.3.7，ARMv7 | 用已验证的[上游 PicoClaw v0.3.1 ARMv7 版本](https://github.com/sipeed/picoclaw/releases/tag/v0.3.1)和[戴妃配置样例](../examples/defy/picoclaw.example.json)先跑工作区与文字问答。戴妃实测用软浮点 ARM 启动器和普通运行身份；适配时核对现有启动器、可写工作区及联网能力。看板和离线唤醒有独立的实测记录 |
| 其它型号 | 先为实际架构构建，再逐项验证联网、录音、屏幕和设备接口。可按需要只部署文字助手、看板或一个设备技能 |

在 Linux 构建机执行。ARMv7 之外可以选 `linux-arm64` 或 `linux-amd64`。

```sh
git clone https://github.com/yxp5123-wq/old-device-home-agent.git
cd old-device-home-agent
./scripts/check.sh
./scripts/build.sh linux-armv7
```

## 配置 Agent 的工作环境

1. 给 PicoClaw 选一个可写的本机配置目录。它读取 `PICOCLAW_HOME` 下的 `config.json`。将对应机型的 JSON 样例复制到本机，设置实际工作区与个人模型配置。模型密钥填在设备的受控本地配置里。
2. 安装[示例工作区](../examples/workspace/)。`AGENTS.md` 说明助手怎么工作，`devices/index.md` 登记你自己的设备，`skills/` 描述已接通的能力。用设备实际可提供的工具和权限填写。
3. Sharp 语音路线还需要配置[本机语音服务](../examples/sharp/voice.example.json)和[PicoClaw 语音配置](../examples/sharp/picoclaw.example.json)。两个样例的本机鉴权占位值填成同一份本地值。模型密钥单独由语音服务读入。红外或局域网设备先核对目标的实际接口，再启用相应技能。
4. 若目标设备已经能运行适配的 PicoClaw，先用 `picoclaw status` 核对工作区，再用 `picoclaw agent -m '请回答已连通'` 验证文字问答。使用原生 Shell 或该机型已经验证的普通权限启动器。Sharp 的语音网关由 `picoclaw gateway` 提供，按[部署说明](DEPLOYMENT.md)接入语音服务和 Android 客户端。

APK 依赖、老系统启动器、录音与播报接口都按机型核对。当前公开版提供源码、样例和验证步骤，完整 Android 打包和安装器仍在完善。

## 验收后给我看结果

- 报告设备实测配置、采用的路线、构建结果和输出路径。
- 先核对状态读取或一句文字问答。接语音时再核对唤醒、收音、转写、Agent 和播报；接家电时再核对执行和实际回读。
- 列出实机通过、模拟通过和待适配的部分。遇到缺少设备权限、依赖或模型配置时，可以先完成 Linux 构建和样例检查，并说明继续需要什么。

[项目结构](ARCHITECTURE.md) · [部署说明](DEPLOYMENT.md) · [实机证据](DEVICE-NOTES.md)
