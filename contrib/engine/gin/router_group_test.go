package gin

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	gingonic "github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	vctx "github.com/zhiyunliu/glue/context"
	"github.com/zhiyunliu/glue/engine"
	"github.com/zhiyunliu/glue/log"
	"github.com/zhiyunliu/glue/middleware"
	_ "github.com/zhiyunliu/xbinding/binding"
)

func newGroupTestHandler(root *engine.RouterGroup) http.Handler {
	gingonic.SetMode(gingonic.TestMode)
	adapter := NewGinEngine(gingonic.New(), engine.WithSrvType("api"), engine.WithLogOptions(&log.Options{}))
	engine.RegistryEngineRoute(adapter, root)
	return adapter.GetImpl().(http.Handler)
}

func okHandler(ctx vctx.Context) interface{} {
	return map[string]string{"result": "ok"}
}

// 相同路径多次调用Group：路由都要保留，各自的中间件互不影响，父级中间件只执行一次。
func TestGroupSamePathIsIndependent(t *testing.T) {
	var trace []string
	mark := func(name string) middleware.Middleware {
		return func(next middleware.Handler) middleware.Handler {
			return func(ctx vctx.Context) interface{} {
				trace = append(trace, name)
				return next(ctx)
			}
		}
	}

	root := engine.NewRouterGroup("")
	root.Use(mark("root"))
	root.Group("/g", mark("first")).Handle("/first", okHandler)
	second := root.Group("/g", mark("second"))
	second.Handle("/second", okHandler)
	second.Group("/sub", mark("sub1")).Handle("/a", okHandler)
	second.Group("/sub").Handle("/b", okHandler)
	root.Group("/g").Handle("/public", okHandler)
	root.Use(mark("late")) //配置文件中的中间件在Group之后才Use，也必须生效

	want := map[string][]string{
		"/g/first":  {"root", "late", "first"},
		"/g/second": {"root", "late", "second"},
		"/g/sub/a":  {"root", "late", "second", "sub1"},
		"/g/sub/b":  {"root", "late", "second"},
		"/g/public": {"root", "late"},
	}

	handler := newGroupTestHandler(root)
	for path, middlewares := range want {
		trace = nil
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)

		require.Equal(t, http.StatusOK, response.Code, path)
		require.Equal(t, middlewares, trace, path)
	}

	paths := slices.Collect(root.GetPathResult().PathList())
	require.Len(t, paths, len(want))
	for path := range want {
		require.Contains(t, paths, path)
	}
}

// 同名分组内注册了完全相同的路由时，启动阶段直接暴露冲突，不能静默覆盖。
func TestGroupSamePathConflictPanics(t *testing.T) {
	root := engine.NewRouterGroup("")
	root.Group("/g").Handle("/x", okHandler)
	root.Group("/g").Handle("/x", okHandler)

	require.Panics(t, func() { newGroupTestHandler(root) })
}
