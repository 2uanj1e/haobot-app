# source 这个文件：把 Go 的缓存放在仓库里，沙箱里也能编译和测试。
root="$(git rev-parse --show-toplevel)"
export GOCACHE="$root/.cache/go-build" GOMODCACHE="$root/.cache/gomod" GOTOOLCHAIN=local
