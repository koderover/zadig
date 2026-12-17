package service

import (
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"strings"

	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	commonservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/tool/agentupgrade"
	"go.uber.org/zap"
)

const (
	defaultResourceServerURL = "http://resource-server:8080"
	resourceServerURLEnv     = "RESOURCE_SERVER_URL"
	agentResourcesRoutePath  = "/api/aslan/vm/agents/resources"
)

func internalResourceServerURL() string {
	if raw := strings.TrimSpace(os.Getenv(resourceServerURLEnv)); raw != "" {
		return strings.TrimRight(raw, "/")
	}
	return defaultResourceServerURL
}

func isInternalAgentResourceBase(base string) bool {
	server, err := commonservice.GetSystemServerURL()
	if err != nil || server == "" {
		return false
	}
	expected := strings.TrimRight(server, "/") + agentResourcesRoutePath
	return strings.TrimRight(base, "/") == expected
}

func ValidateAgentResourceToken(token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return fmt.Errorf("agent token is required")
	}
	vm, err := commonrepo.NewPrivateKeyColl().Find(commonrepo.FindPrivateKeyOption{
		Token: token,
	})
	if err != nil || vm == nil || vm.Agent == nil {
		return fmt.Errorf("invalid agent token")
	}
	if vm.Status == setting.VMOffline || vm.Agent.Disconnected {
		return fmt.Errorf("agent is offline")
	}
	return nil
}

func ValidAgentResourceFilename(name string) bool {
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return false
	}
	if strings.ContainsAny(name, `/\`) || strings.ContainsRune(name, 0) {
		return false
	}
	return path.Clean(name) == name
}

func ProxyAgentResource(w http.ResponseWriter, r *http.Request, filename string, logger *zap.SugaredLogger) {
	if !ValidAgentResourceFilename(filename) {
		http.NotFound(w, r)
		return
	}
	target, err := url.Parse(internalResourceServerURL())
	if err != nil {
		if logger != nil {
			logger.Errorf("invalid internal resource server URL: %v", err)
		}
		http.Error(w, http.StatusText(http.StatusBadGateway), http.StatusBadGateway)
		return
	}
	proxy := &httputil.ReverseProxy{
		Director: func(req *http.Request) {
			req.URL.Scheme = target.Scheme
			req.URL.Host = target.Host
			req.URL.Path = "/agent-resources/" + filename
			req.URL.RawPath = ""
			req.URL.RawQuery = ""
			req.Host = target.Host
			req.Header.Del(agentupgrade.AgentTokenHeader)
			req.Header.Del("Authorization")
		},
		ErrorHandler: func(rw http.ResponseWriter, req *http.Request, err error) {
			if logger != nil {
				logger.Errorf("proxy agent resource %s failed: %v", filename, err)
			}
			http.Error(rw, http.StatusText(http.StatusBadGateway), http.StatusBadGateway)
		},
	}
	proxy.ServeHTTP(w, r)
}
