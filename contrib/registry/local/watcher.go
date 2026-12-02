package local

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/zhiyunliu/glue/registry"
)

var _ registry.Watcher = (*watcher)(nil)

type watcher struct {
	ctx         context.Context
	cancel      context.CancelFunc
	registry    *Registry
	serviceName string
	mu          sync.Mutex
	last        []*registry.ServiceInstance
	initialized bool
	fileWatcher *fsnotify.Watcher
	path        string
	done        chan struct{}
}

func (r *Registry) Watch(ctx context.Context, serviceName string) (registry.Watcher, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path, err := filepath.Abs(r.path)
	if err != nil {
		return nil, err
	}
	fileWatcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, fmt.Errorf("local: create watcher: %w", err)
	}
	if err := fileWatcher.Add(path); err != nil {
		fileWatcher.Close()
		return nil, fmt.Errorf("local: watch directory: %w", err)
	}
	watchCtx, cancel := context.WithCancel(ctx)
	watch := &watcher{ctx: watchCtx, cancel: cancel, registry: r, serviceName: serviceName,
		fileWatcher: fileWatcher, path: path, done: make(chan struct{})}
	go func() {
		defer close(watch.done)
		<-watchCtx.Done()
		fileWatcher.Close()
	}()
	return watch, nil
}

func (w *watcher) Next() ([]*registry.ServiceInstance, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for {
		services, err := w.registry.GetService(w.ctx, w.serviceName)
		if err != nil {
			return nil, err
		}
		if (!w.initialized && len(services) > 0) || (w.initialized && !reflect.DeepEqual(w.last, services)) {
			w.last = cloneServices(services)
			w.initialized = true
			return services, nil
		}
		if err := w.wait(); err != nil {
			return nil, err
		}
	}
}

func (w *watcher) wait() error {
	var ready <-chan time.Time
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		select {
		case <-ready:
			return nil
		case <-w.ctx.Done():
			return w.ctx.Err()
		case event, ok := <-w.fileWatcher.Events:
			if !ok {
				return w.closedError()
			}
			if filepath.Dir(event.Name) == w.path && strings.EqualFold(filepath.Ext(event.Name), ".json") && event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Remove|fsnotify.Rename) != 0 {
				if timer == nil {
					timer = time.NewTimer(20 * time.Millisecond)
					ready = timer.C
				} else {
					timer.Reset(20 * time.Millisecond)
				}
			}
		case err, ok := <-w.fileWatcher.Errors:
			if !ok {
				return w.closedError()
			}
			return fmt.Errorf("local: watch file: %w", err)
		}
	}
}

func (w *watcher) closedError() error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	return fmt.Errorf("local: file watcher closed")
}

func (w *watcher) Stop() error {
	w.cancel()
	<-w.done
	return nil
}

func cloneServices(services []*registry.ServiceInstance) []*registry.ServiceInstance {
	result := make([]*registry.ServiceInstance, 0, len(services))
	for _, service := range services {
		copyService := *service
		copyService.Endpoints = append([]registry.ServerItem(nil), service.Endpoints...)
		if service.Metadata != nil {
			copyService.Metadata = make(map[string]string, len(service.Metadata))
			for key, value := range service.Metadata {
				copyService.Metadata[key] = value
			}
		}
		result = append(result, &copyService)
	}
	return result
}
