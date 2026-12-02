package local

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/zhiyunliu/glue/registry"
)

var _ registry.Registrar = (*Registry)(nil)

type options struct {
	Group    string   `json:"group"`
	Cluster  string   `json:"cluster"`
	Clusters []string `json:"clusters"`
}

func (o options) GetGroup() string   { return o.Group }
func (o options) GetCluster() string { return o.Cluster }
func (o options) GetClusters() []string {
	if len(o.Clusters) == 0 {
		return []string{o.Cluster}
	}
	return append([]string(nil), o.Clusters...)
}

type Registry struct {
	path string
	opts options
}

func New(path string) (*Registry, error) {
	if path == "" {
		return nil, fmt.Errorf("local: directory path is required")
	}
	reg := &Registry{
		path: path,
		opts: options{Group: "DEFAULT_GROUP", Cluster: "DEFAULT"},
	}
	if _, err := reg.load(); err != nil {
		return nil, err
	}
	return reg, nil
}

func (r *Registry) Name() string                          { return "local" }
func (r *Registry) ServerConfigs() string                 { return r.path }
func (r *Registry) GetOptions() registry.RegistrarOptions { return r.opts }
func (r *Registry) GetImpl() any                          { return r }
func (r *Registry) Register(ctx context.Context, _ *registry.ServiceInstance) error {
	return ctx.Err()
}
func (r *Registry) Deregister(ctx context.Context, _ *registry.ServiceInstance) error {
	return ctx.Err()
}

func (r *Registry) load() ([]*registry.ServiceInstance, error) {
	entries, err := os.ReadDir(r.path)
	if err != nil {
		return nil, fmt.Errorf("local: read registry directory: %w", err)
	}
	services := make([]*registry.ServiceInstance, 0)
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
			continue
		}
		path := filepath.Join(r.path, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("local: read %s: %w", path, err)
		}
		var service *registry.ServiceInstance
		if err := json.Unmarshal(data, &service); err != nil {
			return nil, fmt.Errorf("local: decode %s: %w", path, err)
		}
		if service == nil || service.Name == "" || len(service.Endpoints) == 0 {
			return nil, fmt.Errorf("local: %s requires name and endpoints", path)
		}
		for endpointIndex := range service.Endpoints {
			endpoint := &service.Endpoints[endpointIndex]
			parsed, err := url.Parse(endpoint.EndpointURL)
			if err != nil || parsed.Scheme == "" || parsed.Host == "" {
				return nil, fmt.Errorf("local: %s has invalid endpoint %q", path, endpoint.EndpointURL)
			}
			if endpoint.ServiceName == "" {
				endpoint.ServiceName = service.Name
			}
		}
		services = append(services, service)
	}
	return services, nil
}

func (r *Registry) GetService(ctx context.Context, serviceName string, opts ...registry.GetServiceOption) ([]*registry.ServiceInstance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	getOpts := &registry.GetServiceOptions{HealthyOnly: true}
	for _, option := range opts {
		option(getOpts)
	}
	services, err := r.load()
	if err != nil {
		return nil, err
	}
	result := make([]*registry.ServiceInstance, 0)
	for _, service := range services {
		if getOpts.HealthyOnly && !service.Healthy {
			continue
		}
		endpoints := make([]registry.ServerItem, 0)
		for _, endpoint := range service.Endpoints {
			if endpoint.ServiceName == serviceName {
				endpoints = append(endpoints, endpoint)
			}
		}
		if len(endpoints) > 0 {
			service.Name = serviceName
			service.Endpoints = endpoints
			result = append(result, service)
		}
	}
	return result, nil
}

func (r *Registry) GetAllServicesInfo(ctx context.Context) (registry.ServiceList, error) {
	if err := ctx.Err(); err != nil {
		return registry.ServiceList{}, err
	}
	services, err := r.load()
	if err != nil {
		return registry.ServiceList{}, err
	}
	names := make(map[string]struct{})
	for _, service := range services {
		for _, endpoint := range service.Endpoints {
			names[endpoint.ServiceName] = struct{}{}
		}
	}
	list := registry.ServiceList{NameList: make([]string, 0, len(names)), Count: int64(len(names))}
	for name := range names {
		list.NameList = append(list.NameList, name)
	}
	sort.Strings(list.NameList)
	return list, nil
}
