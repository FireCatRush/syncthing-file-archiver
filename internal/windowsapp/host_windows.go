package windowsapp

import (
	"context"
	"errors"
	"fmt"
	"syscall"
	"time"
	"unsafe"

	"syncthing-file-archiver/internal/app"
)

const (
	ownProcess      = 0x10
	stopped         = 1
	starting        = 2
	stopping        = 3
	running         = 4
	ctrlStop        = 1
	ctrlInterrogate = 4
	ctrlShutdown    = 5
	acceptStop      = 1
	acceptShutdown  = 4
)

type serviceStatus struct {
	Kind, State, Accept, ExitCode, Detail, Checkpoint, WaitHint uint32
}
type serviceTableEntry struct {
	Name *uint16
	Main uintptr
}

func (i installation) dispatch() error {
	completed := make(chan error, 1)
	main := syscall.NewCallback(func(argc, argv uintptr) uintptr {
		completed <- i.serviceMain()
		return 0
	})
	table := [2]serviceTableEntry{{Name: wide(i.name), Main: main}, {}}
	ok, _, err := advapi.NewProc("StartServiceCtrlDispatcherW").Call(uintptr(unsafe.Pointer(&table[0])))
	if ok == 0 {
		return fmt.Errorf("只能由 Windows 服务管理器启动服务进程：%w", err)
	}
	return <-completed
}

func (i installation) serviceMain() error {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	handler := syscall.NewCallback(func(code, event, eventData, context uintptr) uintptr {
		switch code {
		case ctrlStop, ctrlShutdown:
			stop() // The SCM callback must return promptly.
		case ctrlInterrogate:
		default:
			return 120 // ERROR_CALL_NOT_IMPLEMENTED
		}
		return 0
	})
	h, _, err := advapi.NewProc("RegisterServiceCtrlHandlerExW").Call(uintptr(unsafe.Pointer(wide(i.name))), handler, 0)
	if h == 0 {
		return err
	}
	report := func(s serviceStatus) error {
		ok, _, e := advapi.NewProc("SetServiceStatus").Call(h, uintptr(unsafe.Pointer(&s)))
		if ok == 0 {
			return e
		}
		return nil
	}
	launch := func(ctx context.Context) error {
		return app.RunManaged(ctx, i.role, "service")
	}
	ready := func() bool {
		snap, e := app.LocalStatus(i.role)
		return e == nil && snap.Runtime == "service"
	}
	return lifecycle(ctx, report, launch, ready)
}

// Keep the SCM's view synchronized with the worker and wait for its normal
// cleanup, including cancellation of Syncthing and removal of the session.
// A genuine startup/runtime failure has a nonzero status for recovery actions.
func lifecycle(parent context.Context, report func(serviceStatus) error, run func(context.Context) error, ready func() bool) (result error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	defer func() {
		status := serviceStatus{Kind: ownProcess, State: stopped}
		if result != nil {
			status.ExitCode, status.Detail = 1066, 1
		} // ERROR_SERVICE_SPECIFIC_ERROR
		result = errors.Join(result, report(status))
	}()
	state := serviceStatus{Kind: ownProcess, State: starting, Checkpoint: 1, WaitHint: 15000}
	if err := report(state); err != nil {
		return err
	}
	work := make(chan error, 1)
	go func() { work <- run(ctx) }()
	online := make(chan struct{})
	go func() {
		t := time.NewTicker(250 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if ready() {
					close(online)
					return
				}
			}
		}
	}()
	timeout := time.NewTimer(75 * time.Second)
	defer timeout.Stop()
	progress := time.NewTicker(3 * time.Second)
	defer progress.Stop()
	for {
		select {
		case err := <-work:
			if ctx.Err() != nil {
				// The worker can observe cancellation before the control loop.
				// Report the same successful stop in either scheduling order.
				if errors.Is(err, context.Canceled) {
					err = nil
				}
				ending := serviceStatus{Kind: ownProcess, State: stopping, Checkpoint: 1, WaitHint: 15000}
				return errors.Join(err, report(ending))
			}
			return err
		case <-online:
			online = nil
			state = serviceStatus{Kind: ownProcess, State: running, Accept: acceptStop | acceptShutdown}
			timeout.Stop()
			progress.Stop()
			if err := report(state); err != nil {
				result = err
				cancel()
			}
			if result == nil {
				continue
			}
		case <-progress.C:
			state.Checkpoint++
			if err := report(state); err != nil {
				result = err
				cancel()
			}
			if result == nil {
				continue
			}
		case <-timeout.C:
			result = errors.New("Windows 服务启动超时，请检查配置、磁盘和服务账号权限")
			cancel()
		case <-ctx.Done():
		}
		break
	}
	state = serviceStatus{Kind: ownProcess, State: stopping, Checkpoint: 1, WaitHint: 15000}
	result = errors.Join(result, report(state))
	progress.Reset(3 * time.Second)
	timeout.Reset(45 * time.Second)
	for {
		select {
		case err := <-work:
			if errors.Is(err, context.Canceled) {
				err = nil
			}
			return errors.Join(result, err)
		case <-progress.C:
			state.Checkpoint++
			if err := report(state); err != nil && result == nil {
				result = err
			}
		case <-timeout.C:
			return errors.Join(result, errors.New("后台程序未能及时停止"))
		}
	}
}
