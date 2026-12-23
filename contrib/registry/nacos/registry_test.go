package nacos

import (
	"context"
	"errors"
	"testing"

	"github.com/nacos-group/nacos-sdk-go/v2/clients/naming_client"
	"github.com/nacos-group/nacos-sdk-go/v2/model"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	"github.com/zhiyunliu/glue/registry"
)

// fakeNamingClient 模拟SDK对空实例列表的处理：
// SelectAllInstances返回空列表，SelectInstances返回error。
type fakeNamingClient struct {
	naming_client.INamingClient
	instances []model.Instance
	err       error
	callback  func([]model.Instance, error)
}

func (c *fakeNamingClient) SelectAllInstances(vo.SelectAllInstancesParam) ([]model.Instance, error) {
	return c.instances, c.err
}

func (c *fakeNamingClient) SelectInstances(param vo.SelectInstancesParam) (result []model.Instance, err error) {
	if c.err != nil {
		return nil, c.err
	}
	if len(c.instances) == 0 {
		return nil, errors.New("instance list is empty!")
	}
	for _, in := range c.instances {
		if in.Healthy == param.HealthyOnly && in.Enable && in.Weight > 0 {
			result = append(result, in)
		}
	}
	return result, nil
}

func (c *fakeNamingClient) Subscribe(param *vo.SubscribeParam) error {
	c.callback = param.SubscribeCallback
	return nil
}

func (c *fakeNamingClient) push(instances []model.Instance) {
	c.instances = instances
	c.callback(instances, nil)
}

func newTestInstance(ip string) model.Instance {
	return model.Instance{Ip: ip, Port: 9000, Weight: 100, Healthy: true, Enable: true, Metadata: map[string]string{"scheme": "grpc"}}
}

func newTestRegistry(cli naming_client.INamingClient) *Registry {
	return New(cli, nil, &options{Group: "DEFAULT_GROUP", Cluster: "DEFAULT"})
}

func TestWatcherNextAllOffline(t *testing.T) {
	cli := &fakeNamingClient{}
	watcher, err := newTestRegistry(cli).Watch(context.Background(), "rpc.demo")
	if err != nil {
		t.Fatal(err)
	}

	for _, instances := range [][]model.Instance{
		{newTestInstance("127.0.0.1")},
		nil, //全部下线
		{newTestInstance("127.0.0.1")},
	} {
		cli.push(instances)
		services, err := watcher.Next()
		if err != nil || len(services) != len(instances) {
			t.Fatalf("services=%v err=%v, want %d services", services, err, len(instances))
		}
	}
}

func TestGetServiceEmptyAndError(t *testing.T) {
	cli := &fakeNamingClient{}
	reg := newTestRegistry(cli)

	services, err := reg.GetService(context.Background(), "rpc.demo")
	if err != nil || len(services) != 0 {
		t.Fatalf("services=%v err=%v, want empty list without error", services, err)
	}

	//查询失败不能被当成"全部下线"
	cli.err = errors.New("query failed")
	if _, err = reg.GetService(context.Background(), "rpc.demo"); !errors.Is(err, cli.err) {
		t.Fatalf("err=%v, want %v", err, cli.err)
	}
}

func TestGetServiceFilter(t *testing.T) {
	healthy, unhealthy, disabled, zeroWeight := newTestInstance("10.0.0.1"), newTestInstance("10.0.0.2"), newTestInstance("10.0.0.3"), newTestInstance("10.0.0.4")
	unhealthy.Healthy = false
	disabled.Enable = false
	zeroWeight.Weight = 0
	reg := newTestRegistry(&fakeNamingClient{instances: []model.Instance{healthy, unhealthy, disabled, zeroWeight}})

	for healthyOnly, want := range map[bool]string{true: "grpc://10.0.0.1:9000", false: "grpc://10.0.0.2:9000"} {
		services, err := reg.GetService(context.Background(), "rpc.demo", registry.WithHealthyOnly(healthyOnly))
		if err != nil {
			t.Fatal(err)
		}
		if len(services) != 1 || services[0].Endpoints[0].EndpointURL != want {
			t.Fatalf("healthyOnly=%v services=%+v, want %s", healthyOnly, services, want)
		}
	}
}
