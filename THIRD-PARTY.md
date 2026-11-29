# 第三方来源

- PicoClaw 固定上游 [v0.3.1](https://github.com/sipeed/picoclaw/releases/tag/v0.3.1)，版本提交 `2cf030d2fd3b871d7ec17e3be34c24688aac76da`。项目分发适配补丁，原版权及 MIT 许可在 [patches/PicoClaw-LICENSE](patches/PicoClaw-LICENSE)。
- Go 依赖通过各模块的 `go.mod` 和 `go.sum` 定位，适用其上游许可。
- 安卓构建工具从 [Android SDK](https://developer.android.com/tools) 获取。离线唤醒适配使用 [PocketSphinx](https://github.com/cmusphinx/pocketsphinx)，配套 JNI、声学模型按各自来源获取。
- 天气看板的信任证书为 [Let's Encrypt 的 ISRG Root X1](https://letsencrypt.org/certificates/)。天气图标为本项目制作的素材。
