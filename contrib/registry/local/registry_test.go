package local

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/zhiyunliu/glue/config"
	"github.com/zhiyunliu/glue/registry"
)

const sampleServices = `{"id":"one","name":"app","healthy":true,"weight":100,"version":"v1","metadata":{"zone":"a"},"endpoints":[{"service_name":"rpc.demo","endpoint_url":"grpc://127.0.0.1:9000"},{"service_name":"api.demo","endpoint_url":"http://127.0.0.1:8000"}]}`

const unhealthyService = `{"id":"two","name":"rpc.demo","healthy":false,"endpoints":[{"endpoint_url":"grpc://127.0.0.1:9001"}]}`

func writeServices(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestRegistry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "services.json")
	writeServices(t, path, sampleServices)
	dir := filepath.Dir(path)
	writeServices(t, filepath.Join(dir, "unhealthy.JSON"), unhealthyService)
	writeServices(t, filepath.Join(dir, "ignored.txt"), "invalid json")
	if err := os.Mkdir(filepath.Join(dir, "nested.json"), 0700); err != nil {
		t.Fatal(err)
	}
	writeServices(t, filepath.Join(dir, "nested.json", "ignored.json"), "invalid json")
	reg, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	services, err := reg.GetService(ctx, "rpc.demo")
	if err != nil || len(services) != 1 {
		t.Fatalf("services=%v err=%v", services, err)
	}
	service := services[0]
	if service.Name != "rpc.demo" || service.ID != "one" || service.Weight != 100 || service.Version != "v1" || service.Metadata["zone"] != "a" || len(service.Endpoints) != 1 {
		t.Fatalf("unexpected service: %+v", service)
	}
	services, err = reg.GetService(ctx, "rpc.demo", registry.WithHealthyOnly(false))
	if err != nil || len(services) != 2 {
		t.Fatalf("services=%v err=%v", services, err)
	}
	list, err := reg.GetAllServicesInfo(ctx)
	if err != nil || list.Count != 2 || !reflect.DeepEqual(list.NameList, []string{"api.demo", "rpc.demo"}) {
		t.Fatalf("list=%+v err=%v", list, err)
	}
	if err := reg.Register(ctx, service); err != nil {
		t.Fatal(err)
	}
	if err := reg.Deregister(ctx, service); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != sampleServices {
		t.Fatalf("file changed: %s err=%v", data, err)
	}
	services, err = reg.GetService(ctx, "missing")
	if err != nil || len(services) != 0 {
		t.Fatalf("services=%v err=%v", services, err)
	}
}

func TestWatcher(t *testing.T) {
	path := filepath.Join(t.TempDir(), "services.json")
	writeServices(t, path, sampleServices)
	reg, err := New(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	watch, err := reg.Watch(ctx, "rpc.demo")
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Stop()
	services, err := watch.Next()
	if err != nil || len(services) != 1 {
		t.Fatalf("services=%v err=%v", services, err)
	}
	services[0].Metadata["zone"] = "mutated"
	services[0].Endpoints[0].EndpointURL = "mutated"
	result := make(chan error, 1)
	go func() { _, nextErr := watch.Next(); result <- nextErr }()
	select {
	case err := <-result:
		t.Fatalf("unchanged snapshot returned: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	if err := watch.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("stop error: %v", err)
	}
	if err := watch.Stop(); err != nil {
		t.Fatal(err)
	}

	watch, err = reg.Watch(ctx, "rpc.demo")
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Stop()
	if _, err := watch.Next(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	services, err = watch.Next()
	if err != nil || len(services) != 0 {
		t.Fatalf("empty update=%v err=%v", services, err)
	}
	writeServices(t, path, sampleServices)
	services, err = watch.Next()
	if err != nil || len(services) != 1 {
		t.Fatalf("restored update=%v err=%v", services, err)
	}
}

func TestWatcherFileReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "services.json")
	writeServices(t, path, sampleServices)
	reg, err := New(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	watch, err := reg.Watch(ctx, "rpc.demo")
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Stop()
	if _, err := watch.Next(); err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{unhealthyService, sampleServices} {
		result := make(chan error, 1)
		go func() {
			_, nextErr := watch.Next()
			result <- nextErr
		}()
		temporary := filepath.Join(filepath.Dir(path), "replacement.tmp")
		writeServices(t, temporary, content)
		select {
		case err := <-result:
			t.Fatalf("unrelated file triggered Next: %v", err)
		case <-time.After(20 * time.Millisecond):
		}
		if err := os.Rename(temporary, path); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-result:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("file replacement did not wake Next")
		}
	}
}

func TestWatcherDirectoryChanges(t *testing.T) {
	dir := t.TempDir()
	reg, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	watch, err := reg.Watch(ctx, "rpc.demo")
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Stop()
	path := filepath.Join(dir, "demo.json")
	for _, wantCount := range []int{1, 0} {
		result := make(chan error, 1)
		go func() {
			services, nextErr := watch.Next()
			if nextErr == nil && len(services) != wantCount {
				nextErr = fmt.Errorf("got %d services, want %d", len(services), wantCount)
			}
			result <- nextErr
		}()
		select {
		case err := <-result:
			t.Fatalf("Next returned before directory change: %v", err)
		case <-time.After(30 * time.Millisecond):
		}
		if wantCount == 1 {
			temporary := filepath.Join(dir, "demo.tmp")
			writeServices(t, temporary, sampleServices)
			if err := os.Rename(temporary, path); err != nil {
				t.Fatal(err)
			}
		} else if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-result:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("directory change did not wake Next")
		}
	}
}

func TestEmptyWatcherWaits(t *testing.T) {
	path := t.TempDir()
	reg, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	watch, err := reg.Watch(ctx, "missing")
	if err != nil {
		t.Fatal(err)
	}
	defer watch.Stop()
	if _, err := watch.Next(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error=%v", err)
	}
}

func TestInvalidFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "services.json")
	if _, err := New(path); err == nil {
		t.Fatal("expected missing file error")
	}
	if _, err := New(""); err == nil {
		t.Fatal("expected empty path error")
	}
	for _, content := range []string{`{`, `{}`, `null`, `[]`, `{"name":"demo"}`, `{"name":"demo","endpoints":[{"endpoint_url":"invalid"}]}`} {
		writeServices(t, path, content)
		if _, err := New(filepath.Dir(path)); err == nil {
			t.Fatalf("accepted invalid content: %s", content)
		}
	}
	writeServices(t, path, sampleServices)
	if _, err := New(path); err == nil {
		t.Fatal("expected directory required error")
	}
	reg, err := New(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	writeServices(t, path, `{`)
	if _, err := reg.GetService(context.Background(), "rpc.demo"); err == nil {
		t.Fatal("expected reload error")
	}
}

func TestFactory(t *testing.T) {
	path := t.TempDir()
	writeServices(t, filepath.Join(path, "services.json"), sampleServices)
	encodedPath, err := json.Marshal(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.New(config.WithDecoder(func(value *config.KeyValue, target map[string]interface{}) error {
		return json.Unmarshal(value.Value, &target)
	}))
	defer cfg.Close()
	configName := filepath.Base(filepath.Dir(path))
	if err := cfg.Source(config.NewStrSource(`{"registry":"local://` + configName + `","local":{"` + configName + `":{"dir":` + string(encodedPath) + `,"options":{"group":"dev","cluster":"test"}}}}`)); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Load(); err != nil {
		t.Fatal(err)
	}
	reg, err := registry.GetRegistrar(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if reg.Name() != "local" || reg.ServerConfigs() != path || reg.GetOptions().GetGroup() != "dev" || reg.GetOptions().GetCluster() != "test" || !reflect.DeepEqual(reg.GetOptions().GetClusters(), []string{"test"}) || reg.GetImpl() != reg {
		t.Fatalf("unexpected registrar: %+v", reg)
	}
}
