# 旧机新家

项目目标是把闲置安卓设备做成低功耗的家庭 AI 助手和智能中枢。Sharp SBM303SH 是首台实机。

先看 README、docs/DEPLOYMENT.md 和 docs/DEVICE-NOTES.md。部署时先确定机型、安卓 API、CPU 架构、权限和音频能力。默认先在 Linux 运行 `./scripts/check.sh`，按目标架构运行 `./scripts/build.sh`。实际设备配置从 `examples` 整理生成，模型密钥、个人记忆和设备凭证使用本机受控位置。

让 Agent 根据目标、当前信息、记忆和真实回执选择工具。工具处理权限、实际操作和状态回读。验证时记录 Agent 的选择、程序拦截、业务结果及延迟；合法路径可以不同。

真机状态和模拟测试结果分别标注。项目当前的手机源代码适配 Android 4.2，其他机型的能力按自行核验结果填写。
