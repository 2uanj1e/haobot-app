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

## 升级与回退

将新镜像包和对应的 `.sha256` 文件复制到 NAS 上 `compose.yaml` 所在目录。记下旧镜像的短提交号，然后在旧容器运行时备份。

```sh
sudo docker exec phone-handoff haobot-agent backup -o "/data/haobot-backup-$(date +%Y%m%d-%H%M%S).tar.gz"
```

备份文件在 NAS 的 `DATA_DIR` 中，含全部短信、通话录音和密钥。请妥善保管，升级验证完毕后移到安全位置或删除。

把 `.env` 中的 `TAG` 改成新镜像的短提交号，再从上面的 `. ./.env` 开始重跑校验、加载和启动命令。旧镜像仍在 NAS 上。要回退，把 `TAG` 改回旧的短提交号，再运行以下命令。

```sh
sudo docker compose up -d
```

如果旧版本读不了新版写入的数据，先停止容器，再用 `haobot-agent restore` 恢复升级前的备份。已有数据库的覆盖选项和恢复步骤见上游 README 的[「迁移到另一台机器」](../README.md#迁移到另一台机器)。
