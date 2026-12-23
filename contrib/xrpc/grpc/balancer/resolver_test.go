package balancer

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/zhiyunliu/glue/registry"
	"google.golang.org/grpc"
	"google.golang.org/grpc/balancer"
	"google.golang.org/grpc/balancer/roundrobin"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/resolver"
	"google.golang.org/grpc/status"
)

type fakeRegistrar struct {
	registry.Registrar
	mu        sync.Mutex
	instances []*registry.ServiceInstance
	event     chan struct{}
}

func newFakeRegistrar(addrs ...string) *fakeRegistrar {
	r := &fakeRegistrar{event: make(chan struct{}, 1)}
	r.set(addrs...)
	return r
}

// set 只修改实例，不触发通知
func (r *fakeRegistrar) set(addrs ...string) {
	instances := make([]*registry.ServiceInstance, 0, len(addrs))
	for _, addr := range addrs {
		instances = append(instances, &registry.ServiceInstance{
			Name:      "rpc.demo",
			Metadata:  map[string]string{"scheme": "grpc"},
			Endpoints: []registry.ServerItem{{ServiceName: "rpc.demo", EndpointURL: "grpc://" + addr}},
		})
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.instances = instances
}

func (r *fakeRegistrar) push(addrs ...string) {
	r.set(addrs...)
	r.event <- struct{}{}
}

func (r *fakeRegistrar) GetService(context.Context, string, ...registry.GetServiceOption) ([]*registry.ServiceInstance, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.instances, nil
}

func (r *fakeRegistrar) Watch(ctx context.Context, name string) (registry.Watcher, error) {
	return &fakeWatcher{ctx: ctx, registrar: r}, nil
}

type fakeWatcher struct {
	ctx       context.Context
	registrar *fakeRegistrar
}

func (w *fakeWatcher) Next() ([]*registry.ServiceInstance, error) {
	select {
	case <-w.ctx.Done():
		return nil, w.ctx.Err()
	case <-w.registrar.event:
		return w.registrar.GetService(w.ctx, "")
	}
}

func (w *fakeWatcher) Stop() error { return nil }

// fakeClientConn 地址为空时返回ErrBadResolverState，与grpc的行为一致
type fakeClientConn struct {
	resolver.ClientConn
	states chan []resolver.Address
}

func (c *fakeClientConn) UpdateState(state resolver.State) error {
	c.states <- state.Addresses
	if len(state.Addresses) == 0 {
		return balancer.ErrBadResolverState
	}
	return nil
}

func (c *fakeClientConn) expect(t *testing.T, want int) {
	t.Helper()
	select {
	case addrs := <-c.states:
		if len(addrs) != want {
			t.Fatalf("addresses=%v, want %d", addrs, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("UpdateState not called, want %d addresses", want)
	}
}

func startHealthServer(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	healthpb.RegisterHealthServer(server, health.NewServer())
	go server.Serve(listener)
	t.Cleanup(server.Stop)
	return listener.Addr().String()
}

// 服务进程一直存活，仅在注册中心下线后，不能再被调用；重新上线后恢复。
func TestResolverAllInstancesOffline(t *testing.T) {
	for _, policy := range []string{roundrobin.Name, LocalFirst} {
		t.Run(policy, func(t *testing.T) {
			t.Parallel()
			addr := startHealthServer(t)
			registrar := newFakeRegistrar(addr)
			target, _ := url.Parse("grpc://rpc.demo/health")
			conn, err := grpc.NewClient(target.String(),
				grpc.WithTransportCredentials(insecure.NewCredentials()),
				grpc.WithDefaultServiceConfig(fmt.Sprintf(`{"LoadBalancingPolicy":"%s"}`, policy)),
				grpc.WithResolvers(NewRegistrarBuilder(context.Background(), registrar, target)),
			)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()

			client := healthpb.NewHealthClient(conn)
			waitCode := func(step string, want codes.Code) {
				t.Helper()
				var err error
				for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
					_, err = client.Check(ctx, &healthpb.HealthCheckRequest{})
					cancel()
					if status.Code(err) == want {
						return
					}
				}
				t.Fatalf("%s: err=%v, want code %v", step, err, want)
			}

			waitCode("online", codes.OK)
			registrar.push()
			waitCode("all offline", codes.Unavailable)
			registrar.push(addr)
			waitCode("online again", codes.OK)
		})
	}
}

// 首次解析为空也要通知grpc，否则请求会阻塞到超时
func TestResolverFirstResolveEmpty(t *testing.T) {
	t.Parallel()
	conn := &fakeClientConn{states: make(chan []resolver.Address, 8)}
	r := NewResolver(newFakeRegistrar(), "rpc.demo", conn)
	defer r.Close()

	r.ResolveNow(resolver.ResolveNowOptions{})
	conn.expect(t, 0)
}

// 下线后需要记录空地址：相同地址重新上线但没有收到推送时，依赖定时刷新恢复
func TestResolverRecoverWithoutPush(t *testing.T) {
	t.Parallel()
	registrar := newFakeRegistrar("127.0.0.1:9000")
	conn := &fakeClientConn{states: make(chan []resolver.Address, 8)}
	r := NewResolver(registrar, "rpc.demo", conn).(*registrarResolver)
	defer r.Close()

	r.ResolveNow(resolver.ResolveNowOptions{})
	conn.expect(t, 1)
	registrar.push()
	conn.expect(t, 0)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		if !r.checkChange([]resolver.Address{}) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("empty addresses not recorded")
		}
	}

	registrar.set("127.0.0.1:9000")
	r.ResolveNow(resolver.ResolveNowOptions{})
	conn.expect(t, 1)
}

// 刚创建就关闭时，协程可能还未启动，不能panic
func TestResolverCloseImmediately(t *testing.T) {
	t.Parallel()
	var wg sync.WaitGroup
	for i := 0; i < 3000; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			conn := &fakeClientConn{states: make(chan []resolver.Address, 8)}
			r := NewResolver(newFakeRegistrar("127.0.0.1:9000"), "rpc.demo", conn)
			r.ResolveNow(resolver.ResolveNowOptions{})
			<-conn.states
			r.Close()
		}()
	}
	wg.Wait()
}

// 非空地址更新失败时不能记录为已生效
func TestResolverUpdateStateError(t *testing.T) {
	r := &registrarResolver{serviceName: "rpc.demo", rwMutex: &sync.RWMutex{}, clientConn: errClientConn{}}
	addresses := []resolver.Address{{Addr: "127.0.0.1:9000"}}
	r.updateState("test", addresses)
	if !r.checkChange(addresses) {
		t.Fatal("failed update should be retried")
	}
}

type errClientConn struct{ resolver.ClientConn }

func (errClientConn) UpdateState(resolver.State) error { return errors.New("update failed") }
