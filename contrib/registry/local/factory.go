package local

import (
	"fmt"

	"github.com/zhiyunliu/glue/config"
	"github.com/zhiyunliu/glue/registry"
)

type localFactory struct{}

func (f *localFactory) Name() string { return "local" }

func (f *localFactory) Create(cfg config.Config) (registry.Registrar, error) {
	settings := struct {
		Dir     string  `json:"dir"`
		Options options `json:"options"`
	}{Options: options{Group: "DEFAULT_GROUP", Cluster: "DEFAULT"}}
	if err := cfg.ScanTo(&settings); err != nil {
		return nil, fmt.Errorf("local: config: %w", err)
	}
	reg, err := New(settings.Dir)
	if err != nil {
		return nil, err
	}
	reg.opts = settings.Options
	return reg, nil
}

func init() {
	registry.Register(&localFactory{})
}
