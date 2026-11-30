# Windows NAS 电源控制示例

`power.py` 在能访问 NAS 局域网的 Linux 主机运行，依赖 Python 3 和 OpenSSH。将 `power.example.json` 复制为本机配置，填入 NAS 的局域网 IPv4、子网广播地址和有线网卡 MAC。用自己的 SSH 配置登记 `ssh_alias`，先核对主机指纹及普通关机权限。开机需要 NAS 支持 Wake-on-LAN，并在固件和网卡上启用。

```bash
python3 power.py /path/to/local-nas.json status
python3 power.py /path/to/local-nas.json on
python3 power.py /path/to/local-nas.json off
```

脚本向标准输出逐行发送 JSON。网页后端收到 `dispatched` 可立即显示正在唤醒或关机，随后用 `online`、`offline` 或 `unconfirmed` 更新界面。示例在正常关机命令返回成功后还会连续三次查询 SSH 和 SMB 均不可达，才报 `offline`。这个状态代表网络读数。需要核实 Windows 确实执行关机时，复开后再读系统关机事件。单独查状态时，两个端口都不可达只报 `unreachable`。

接到已有的网页控制台时，设备名称映射到服务端固定配置，登录用户从下拉列表选择已登记设备即可。状态读取与指令提交若共用一条单任务终端，放进同一队列，把后续离线核查留给后台任务。终端明确返回「忙且未执行」时，可在队列中限时重试。已经接受或结果不明的操作保留原回执。手机端可以使用网页界面，独立 Android 客户端按目标机型选用。
