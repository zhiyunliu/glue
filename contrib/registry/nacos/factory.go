package nacos

import (
	"fmt"
	"strings"

	"github.com/nacos-group/nacos-sdk-go/v2/clients"
	"github.com/nacos-group/nacos-sdk-go/v2/clients/naming_client"
	"github.com/nacos-group/nacos-sdk-go/v2/common/constant"
	"github.com/nacos-group/nacos-sdk-go/v2/model"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
	"github.com/zhiyunliu/glue/config"
	"github.com/zhiyunliu/glue/contrib/nacos"
	"github.com/zhiyunliu/glue/registry"
	"github.com/zhiyunliu/golibs/xenv"
)

type nacosFactory struct {
}

func (f *nacosFactory) Name() string {
	return "nacos"
}

func (f *nacosFactory) Create(cfg config.Config) (registry.Registrar, error) {

	ncp, err := nacos.GetClientParam(cfg)
	if err != nil {
		return nil, err
	}

	namingClient, err := clients.NewNamingClient(*ncp)
	if err != nil {
		return nil, fmt.Errorf("nacos NewNamingClient error:%+v", err)
	}

	opts := &options{
		Prefix:  "/microservices",
		Cluster: "DEFAULT",
		Group:   constant.DEFAULT_GROUP,
		Weight:  100,
	}

	err = cfg.Value("options").ScanTo(opts)
	if err != nil {
		return nil, fmt.Errorf("nacos options error:%+v", err)
	}
	if len(opts.Group) == 0 {
		opts.Group = xenv.Get("NACOS_DISCOVERY_GROUP")
	}
	if len(opts.Cluster) == 0 {
		opts.Cluster = xenv.Get("NACOS_DISCOVERY_CLUSTER")
	}
	addrs := make([]string, 0)

	for _, s := range ncp.ServerConfigs {
		addrs = append(addrs, fmt.Sprintf("%s:%d", s.IpAddr, s.Port))
	}

	opts.serverConfigs = strings.Join(addrs, ",")

	if len(opts.Group) == 0 {
		opts.Group = constant.DEFAULT_GROUP
	}

	return New(namingClient, ncp, opts), nil

}

func init() {
	registry.Register(&nacosFactory{})
}

// selectInstances 查询可用的服务实例，过滤条件与cli.SelectInstances一致。
// 不直接使用cli.SelectInstances：它在实例列表为空时返回error，调用方无法区分"全部下线"和"查询失败"。
func selectInstances(cli naming_client.INamingClient, serviceName, groupName string, clusters []string, healthyOnly bool) ([]model.Instance, error) {
	instances, err := cli.SelectAllInstances(vo.SelectAllInstancesParam{
		ServiceName: serviceName,
		GroupName:   groupName,
		Clusters:    clusters,
	})
	if err != nil {
		return nil, err
	}

	result := make([]model.Instance, 0, len(instances))
	for _, in := range instances {
		if in.Healthy == healthyOnly && in.Enable && in.Weight > 0 {
			result = append(result, in)
		}
	}
	return result, nil
}

func buildServiceInstanceList(serviceName string, instances []model.Instance) []*registry.ServiceInstance {

	items := make([]*registry.ServiceInstance, 0, len(instances))
	for _, in := range instances {
		scheme := in.Metadata["scheme"]
		if scheme == "" {
			scheme = "http"
		}
		rmd := make(map[string]string, len(in.Metadata)+2)
		rmd["scheme"] = scheme
		rmd["cluster"] = in.ClusterName
		for k, v := range in.Metadata {
			rmd[k] = v
		}

		items = append(items, &registry.ServiceInstance{
			ID:       in.InstanceId,
			Name:     in.ServiceName,
			Healthy:  in.Healthy,
			Weight:   int64(in.Weight),
			Version:  in.Metadata["version"],
			Metadata: rmd,
			Endpoints: []registry.ServerItem{
				{
					ServiceName: serviceName,
					EndpointURL: fmt.Sprintf("%s://%s:%d", scheme, in.Ip, in.Port),
				},
			},
		})
	}
	return items
}
