package entry

import (
	"context"
	"errors"
	"os"

	"syncthing-file-archiver/internal/app"
	"syncthing-file-archiver/internal/profile"
	"syncthing-file-archiver/internal/systemd"
)

func checkForeground(profile.Role) error { return nil }

func service(role profile.Role, args []string) error {
	if role != profile.Client {
		return errors.New("Linux 运行包仅提供客户端")
	}
	if len(args) == 1 && args[0] == "run" {
		if os.Geteuid() == 0 || os.Getuid() != os.Geteuid() {
			return errors.New("请使用采集文件的普通账号安装并运行服务，不要以 root 启动客户端")
		}
		return app.RunManaged(context.Background(), role, "systemd")
	}
	return systemd.Command(args)
}
