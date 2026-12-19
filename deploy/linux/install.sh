#!/bin/sh
set -eu
umask 077
CDPATH=
cd -P "$(dirname "$0")"

usage() {
    printf '%s\n' '用法  ./install.sh [--user] [--source /成品目录]' \
        '默认安装开机启动的系统服务，安装时会调用 sudo，运行时使用当前用户。' \
        '--user 仅安装当前用户的服务，通常需登录。' \
        '--source 仅首次配对时使用，路径含空格请加引号。默认使用本目录的 Drop。' \
        '同一目录只选一种服务。切换前请先运行 ./client service uninstall 或 ./client service uninstall --user。' \
        '卸载保留配对、清理设置和所有数据。'
}

scope=
source_dir=
while [ "$#" -gt 0 ]; do
    case "$1" in
        -h|--help|help)
            usage
            exit 0
            ;;
        --user)
            if [ -n "$scope" ]; then usage >&2; exit 1; fi
            scope=--user
            ;;
        --source)
            if [ "$#" -lt 2 ] || [ -n "$source_dir" ]; then usage >&2; exit 1; fi
            shift
            case "$1" in
                /*) source_dir=$1 ;;
                *) echo '请使用成品目录的绝对路径。' >&2; exit 1 ;;
            esac
            ;;
        *) usage >&2; exit 1 ;;
    esac
    shift
done
if [ "$(id -u)" = 0 ]; then
    echo '请以采集文件的普通账号运行 ./install.sh，不要用 sudo 启动整个安装脚本。' >&2
    exit 1
fi
if [ ! -x ./client ] || [ ! -x ./vendor/syncthing ]; then
    echo '未找到完整运行包，请检查解压目录和文件执行权限。' >&2
    exit 1
fi
if [ ! -d /run/systemd/system ] || [ ! -x /usr/bin/systemctl ]; then
    echo '本机未运行 systemd，可执行 ./start.sh 在前台运行。' >&2
    exit 1
fi
if [ -e state/profile.json ]; then
    if [ -n "$source_dir" ]; then
        echo '已配对的设备不能通过安装参数更换目录。' >&2
        exit 1
    fi
    echo '将沿用已有配对和清理设置。已开启自动清理的设备会继续复核待确认文件。'
fi
if [ -n "$scope" ]; then
    if ! /usr/bin/systemctl --user show -p Version --value >/dev/null; then
        echo '无法访问用户服务，请使用采集账号直接登录。临时运行可用 ./start.sh。' >&2
        exit 1
    fi
    echo '将安装用户服务，默认登录后运行。'
else
    for tool in sudo mktemp install ln unlink; do
        if [ ! -x "/usr/bin/$tool" ]; then
            echo "缺少 /usr/bin/$tool，可选择 ./install.sh --user 或 ./start.sh 前台运行。" >&2
            exit 1
        fi
    done
    echo '将安装系统服务，使用当前账号在开机时运行。'
fi
if [ -n "$source_dir" ]; then
    ./client setup --source "$source_dir"
else
    ./client setup
fi
if [ -n "$scope" ]; then
    exec ./client service install "$scope"
fi
exec ./client service install
