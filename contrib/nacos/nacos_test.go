package nacos

import (
	"encoding/json"
	"testing"

	"github.com/zhiyunliu/glue/config"
)

func TestGetClientParamUpdateCacheWhenEmpty(t *testing.T) {
	tests := []struct {
		name string
		body string
		want bool
	}{
		{name: "default", body: `{"client":{"namespace_id":"demo"},"server":[]}`, want: true},
		{name: "enabled", body: `{"client":{"update_cache_when_empty":true},"server":[]}`, want: true},
		{name: "disabled", body: `{"client":{"update_cache_when_empty":false},"server":[]}`, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := config.New(config.WithDecoder(func(value *config.KeyValue, target map[string]interface{}) error {
				return json.Unmarshal(value.Value, &target)
			}))
			defer cfg.Close()
			if err := cfg.Source(config.NewStrSource(tt.body)); err != nil {
				t.Fatal(err)
			}
			if err := cfg.Load(); err != nil {
				t.Fatal(err)
			}
			param, err := GetClientParam(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if got := param.ClientConfig.UpdateCacheWhenEmpty; got != tt.want {
				t.Fatalf("UpdateCacheWhenEmpty=%v, want %v", got, tt.want)
			}
			if !param.ClientConfig.NotLoadCacheAtStart {
				t.Fatal("NotLoadCacheAtStart should stay true by default")
			}
		})
	}
}
