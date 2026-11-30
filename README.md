# 旧机新家

**把家里闲置的安卓手机和平板，变成会听、会看、能操作家电的家庭 AI 助手。**

抽屉里的旧手机，麦克风、喇叭、屏幕、摄像头、传感器和电池还齐全。给它接上 Agent，它就可以在桌上显示时间和天气，听你说「看看电视在哪路信号」，查过设备以后把结果说给你。夏普 SBM303SH 是第一台，我们希望下一台来自你家。

> Old Device Home Agent turns retired Android phones and tablets into low-power home assistants. It reuses their screens, microphones, speakers and sensors, and lets the agent choose tools and report what actually happened. This is an open development preview, first tested on the Sharp SBM303SH.

## 两台老安卓机已经跑起来了

| 实机 | 系统与配置 | 已验证的能力 |
| --- | --- | --- |
| 摩托罗拉戴妃+ MB526 | Android 2.3.7（CM7，API 10），ARMv7 单核 1 GHz，系统可见约 476 MiB 内存 | PicoClaw 真实模型对话、网页读取和搜索、本机终端；时钟天气看板和离线唤醒各自通过实机验证 |
| 夏普 SBM303SH | Android 4.2.2（API 17），ARMv7 四核，系统可见约 1.78 GiB 内存 | 唤醒、语音转写、Agent 工具调用和播报；时钟天气看板、红外及已接入的家电工具 |

旧手机负责交互和使用自身的设备接口，模型推理可以交给外部服务。单核的戴妃已经能跑轻量 Agent，夏普在这个基础上跑通了语音链路。 [两台设备的实测范围](docs/DEVICE-NOTES.md)

## 一台旧夏普已经能做什么

- **开口就能用。** 说「你好夏普」唤醒，手机收音、转写和播报，Agent 根据原话决定要不要查资料或调用工具。
- **查设备，也能操作设备。** 适配的康佳电视可以通过红外和局域网控制。Agent 查询实际状态，再报告音量、输入源或操作结果。单项语音控制播完回待唤醒。开关机先报指令已发送，再报核查结果。
- **把对话带到下一次。** 它能按需要搜索、记笔记，也能保留用户确认的设备约定。旧结论有变化时可以更新。
- **摆在家里就是看板。** 配套安卓源码利用原来的屏幕显示时钟和天气，还能使用设备支持的摄像头、传感器和红外。

[查看实机证据和当前验证范围](docs/DEVICE-NOTES.md)

## Agent 怎么搭起来

手机负责唤醒、收音和播报，**PicoClaw 负责对话、选择工具和记住用户确认的约定**。常用操作做成可复用的技能。比如你说「电视声音再大三格」，Agent 决定调哪台设备、调几格，技能负责读当前音量、执行、再读回实际结果。

换到你家，配置的是模型、已接入的设备、可用的技能和工作区。仓库提供示例，设备接线和使用习惯可以在对话里确认后记下来。 [看 Agent 结构、技能流程和环境配置](docs/ARCHITECTURE.md)

## 先把源码跑起来

Linux 构建机需要 Git、Bash 和 Go 1.25.11 或兼容版本。下面的测试和构建不需要模型密钥。

```bash
git clone https://github.com/yxp5123-wq/old-device-home-agent.git
cd old-device-home-agent
./scripts/check.sh
./scripts/build.sh linux-armv7
```

构建目录会生成 PicoClaw、语音服务、电视工具、终端和归档程序。也可以选择 `linux-amd64` 或 `linux-arm64`。请把要部署的机型和 [设备配置说明](docs/DEPLOYMENT.md) 一起交给你的 AI 助手，由它先构建，再核对该机型的权限和硬件能力。

在夏普真机的同类电视关机测试中，从提交语音到收到首段音频由 19.6 秒降到 3.6 秒。其他设备可参考 [Windows NAS 网页控制示例](examples/nas/) 和 [实机测试条件](docs/DEVICE-NOTES.md)。安卓客户端按机型适配。

## 把部署交给你的 AI 助手

把 [给 AI 的部署说明](docs/AI-SETUP.md) 的地址和你的设备型号发给它。说明书里有可直接复制的请求，也有识别设备、选择适配路线、配置工作区和验收的步骤。Android 2.3.7 的戴妃和 Android 4.2.2 的夏普都有参考路线。

## 下一台想接什么

首版是开发预览。夏普只是第一台，目标是让家里更多闲置设备都能当助手。有人可以给旧平板做看板，有人可以适配一台支持视频输出的手机做媒体中心，也有人可以加一种家电控制接口。轻量服务器和家庭网关都是欢迎尝试的拓展方向。

- 带来一台机型，贴上安卓版本、CPU 架构和已经跑通的功能。
- 用一条可复现的语音用例改善唤醒、延迟或回执。
- 接一种设备，说明怎样拿到可信的状态和执行结果。

[提交机型和测试记录](https://github.com/yxp5123-wq/old-device-home-agent/issues/new) · [看贡献说明](CONTRIBUTING.md)

[项目许可](LICENSE) · [第三方来源和许可](THIRD-PARTY.md)
