# 群晖 NAS 部署

## 在 Mac 上构建并导出

在仓库根目录运行以下命令。如果构建时 Go 模块下载失败，在构建命令中加上 `--build-arg GOPROXY=https://goproxy.cn,direct`。两种下载方式都会按 `go.sum` 校验模块。

```sh
TAG="$(git rev-parse --short HEAD)"
docker buildx build --platform linux/amd64 --provenance=false -f deploy/Dockerfile --build-arg VERSION="$TAG" -t phone-handoff-backend:"$TAG" --load .
docker save phone-handoff-backend:"$TAG" | gzip > "phone-handoff-backend-${TAG}.tar.gz"
shasum -a 256 "phone-handoff-backend-${TAG}.tar.gz" | tee "phone-handoff-backend-${TAG}.tar.gz.sha256"
```

## 在 NAS 上启动

将镜像包、对应的 `.sha256` 文件和 `deploy/compose.yaml` 复制到 NAS 的同一目录。DSM 的 `sudo` 默认会清除导出的环境变量。请在 `compose.yaml` 旁新建 `.env`，Compose 会从中读取配置。将示例中的 `TAG` 换成镜像文件名里的短提交号。`DATA_DIR` 是持久化数据目录的绝对路径，`HOST_PORT` 是管理界面的宿主机端口，默认值为 `9081`。

```dotenv
TAG=请换成短提交号
DATA_DIR=/volume1/docker/phone-handoff/data
HOST_PORT=9081
```

只填端口时，Docker 默认把它发布到 NAS 的所有网络地址，通常也包括 IPv6。试用时建议把 `HOST_PORT` 写成「NAS 的局域网 IP:端口」，例如 `192.168.1.10:9081`（换成你的 NAS 地址），这样只在该地址上监听。改好管理员密码、配好受信任的证书后，再按需开放其他地址。

`compose.yaml` 把宿主机的整条 USB 总线（`/dev/bus/usb`）挂进容器，容器里的进程可以访问 NAS 上的所有 USB 设备，包括 USB 硬盘。按本配置启动时，号小助会自动发现设备，只打开厂商和产品编号与已知模组型号匹配的设备。

在该目录运行以下命令。请用 `sudo mkdir` 新建归 root 所有的数据目录，避免用 File Station 创建它。容器以 root 运行并移除了全部 capabilities，写入数据库和证书时仍受目录权限限制。校验和与 Mac 上的值一致后，才会加载镜像并启动服务。若 NAS 缺少 Compose 子命令，将下文中的 `sudo docker compose` 写成 `sudo docker-compose`。

```sh
. ./.env
sudo mkdir -p "$DATA_DIR" &&
sudo sha256sum -c "phone-handoff-backend-${TAG}.tar.gz.sha256" &&
sudo docker load -i "phone-handoff-backend-${TAG}.tar.gz" &&
sudo docker compose up -d
```

若启动时报 `NanoCPUs can not be set`，说明内核不支持 CFS 配额。在 `.env` 末尾加一行 `CPU_LIMIT=0`，再运行 `sudo docker compose up -d`。这会取消 CPU 硬上限，CPU 争用时仍按较低权重分配，内存上限仍为 512 MiB。

首次启动时，管理员密码只在容器日志中输出一次。容器使用 `json-file` 记录日志，群晖界面的日志页可能为空。可在 NAS 上运行以下命令查看。

```sh
sudo docker logs phone-handoff
```

先登录管理页并修改密码，再运行下方的撤回命令。`down` 会连同容器一起删除这份日志。忘记密码时，可在容器运行期间执行以下命令，按提示输入两次新密码。镜像已设置 `HAOBOT_DATA=/data`。

```sh
sudo docker exec -it phone-handoff haobot-agent passwd
```

撤回时在同一目录运行以下命令。数据保留在 `DATA_DIR`。

```sh
sudo docker compose down
```

## 主机通话（试验）

默认所有电话都由模组自己的 VoLTE 来打。每张卡可以改由 NAS 自己登记 IMS 来打：在网页的「设备 → 通话 → 通话线路」，或 App 的「SIM 卡」页里选「走主机」；选「走模组」就改回来。通话中不能切换。

每次切换，程序会改这块模组自带 VoLTE 的开关，并重启模组一次，这张卡约 30 秒收不到电话和短信。改成走主机时，还要等模组自带的 IMS 连续 45 秒不就绪，程序才登记，前后一两分钟。选择按卡保存，重启程序、换 USB 口都不变；退出时不会改回模组的设置。

`.env` 里的 `HOST_VOICE` 是没选过的卡的默认值：值是模组的 USB 位置，多块用逗号分隔。选过的卡不看它。

```sh
HOST_VOICE=1-1
```

主机通话用 AMR-WB（高清语音）时，发给对方的声音从 12.65 kbit/s 开始，每 0.6 秒升一档，约 3.6 秒升到最高的 23.85；对方要求低一些，或者它的 SDP 说收不了这么高，就停在对方允许的档。环境嘈杂时区别最明显。如果升上去以后对方听到断断续续，在 `.env` 里加一行 `HOST_VOICE_QUALITY=standard`，再运行 `sudo docker compose up -d`，就不再高过 12.65。NAS 上的 `compose.yaml` 里要有 `HAOBOT_HOST_VOICE_QUALITY` 那一行，没有就先换成新版本的，否则这个设置不起作用。每通电话结束时，日志里的「通话结束」会写出收到和发出的各档各有多少帧。

程序不会自己改回走模组。一张卡连续 5 分钟接不到电话时推送一次，恢复并稳定 1 分钟后再推送一次；「设置 → 通知」里的「某张卡接不到电话」可以关掉。NAS 断电、断网或程序没在运行时，发不出这种提醒。

登记以后，运营商可能把这个号的短信改从 IMS 发给 NAS，不再发给模组。程序收下后存进同一个收件箱，通知照常。发短信也由主机从 IMS 发：模组自带的 VoLTE 关着时，让它发短信会卡住近 4 分钟，也发不出去，所以程序不会让它发。

平时要改回由模组打电话，在网页或 App 里选「走模组」就行。只有换回没有「通话线路」的旧镜像时才用下面的命令：旧镜像只看 `HOST_VOICE`，不看网页里的选择，所以先把 `TAG` 改回旧镜像、`HOST_VOICE` 改成空值，运行 `sudo docker compose up -d`，再运行命令。新镜像运行时不要用它改选了「走主机」的卡，程序下次启动又会切回主机。命令会把设置改回 1，重启模组，然后等模组自带的 VoLTE 就绪。它走模组的 3 号 AT 口，不和服务占用的 2 号口冲突。把 `module` 换成 `show` 就只读，可以随时查看当前设置。

```sh
sudo docker exec phone-handoff haobot-agent ims-mode -transport usb -usb-location 1-1 -usb-interface 3 module
```

没选过、也没列在 `HOST_VOICE` 里的模组，如果自带 VoLTE 是关着的，程序会提醒「现在打不了电话」，也不让它发短信，但不会自己去改；在网页或 App 的「通话线路」里点「再试一次」，程序才把它打开。

### EVS

对方手机自己支持 EVS 时，主机通话可以改用 EVS。仓库和默认的镜像里没有这个编码：能用的只有 3GPP 的参考源码（TS 26.443，浮点版），可以自己下载、自己编译，但不能转给别人，带 EVS 的镜像也不要公开或给别人。专利另算，自家以外的用途先问律师。

下载并解开源码以后，构建镜像时多给一个目录，也就是里面有 `lib_com`、`lib_enc`、`lib_dec` 的那个：

```sh
TAG="$(git rev-parse --short HEAD)-evs"
docker buildx build --platform linux/amd64 --provenance=false -f deploy/Dockerfile --build-context evs=/path/to/c-code --build-arg VERSION="$TAG" -t phone-handoff-backend:"$TAG" --load .
```

导出、校验和加载跟普通镜像一样，`TAG` 用带 `-evs` 的这个。

再在 `.env` 里写 `HOST_VOICE_QUALITY=evs`，运行 `sudo docker compose up -d`。程序启动时先按 48 kHz 试编一段声音，日志里有「主机通话可以用 EVS」、采样率和一帧要多久。一帧超过 3 毫秒就改按 16 kHz 再试，这时 EVS 通话只有 16 kHz；16 kHz 也试不通，或者一帧超过 2 毫秒，就写「用不了 EVS」，仍用 AMR-WB。不写这一行时，带 EVS 的镜像也不用 EVS，所以想停用 EVS 不用换镜像，删掉这一行再运行一次就行。

**换回 `6e801d5` 或 `4b8e1cd` 以前，先从 `.env` 删掉 `HOST_VOICE_QUALITY=evs`。** 这两个版本不认识 `evs`，会一直启动失败，电话、短信和网页都用不了。

只有对方的 SDP 把 EVS 排在最前面才选它。排在后面的多半是网络替对方加的，选了要多转码一次，不会更好。打出去时我们把 EVS 排在最前，由对方选。每通电话用的编码和采样率记在通话记录里，网页直接显示，App 要在设置里打开「显示通话编码」；「通话结束」里的「收到的频带」写得更细。录音和 AI 接听仍是 16 kHz。

## 升级与回退

将新镜像包和对应的 `.sha256` 文件复制到 NAS 上 `compose.yaml` 所在目录。新版本的 `deploy/compose.yaml` 有变化时，把旧的改名留着，再换成新的。记下旧镜像的短提交号，然后在旧容器运行时备份。

```sh
sudo docker exec phone-handoff haobot-agent backup -o "/data/haobot-backup-$(date +%Y%m%d-%H%M%S).tar.gz"
```

备份文件在 NAS 的 `DATA_DIR` 中，含全部短信、通话录音和密钥。请妥善保管，升级验证完毕后移到安全位置或删除。

把 `.env` 中的 `TAG` 改成新镜像的短提交号，再从上面的 `. ./.env` 开始重跑校验、加载和启动命令。旧镜像仍在 NAS 上。要回退，把 `TAG` 改回旧的短提交号，再运行以下命令。`.env` 里写过 `HOST_VOICE_QUALITY=evs` 的，回退前先删掉那一行（见「EVS」）。

```sh
sudo docker compose up -d
```

如果旧版本读不了新版写入的数据，先停止容器，再用 `haobot-agent restore` 恢复升级前的备份。已有数据库的覆盖选项和恢复步骤见上游 README 的[「迁移到另一台机器」](../README.md#迁移到另一台机器)。
