package integration

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

type adminRoute struct{ method, path string }

func (r adminRoute) String() string { return r.method + " " + r.path }

var routeParameter = regexp.MustCompile(`\{[^}]+\}`)

// adminRoutes reads every console route out of the router itself, so a new route is covered by the test below
// without anyone remembering to add it.
func adminRoutes(t *testing.T) []adminRoute {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "../../internal/transport/http/router.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var routes []adminRoute
	ast.Inspect(file, func(n ast.Node) bool {
		group, ok := n.(*ast.CallExpr)
		if !ok || len(group.Args) != 2 || literal(group.Args[0]) != "/admin/api" {
			return true
		}
		ast.Inspect(group.Args[1], func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 2 {
				return true
			}
			method, ok := call.Fun.(*ast.SelectorExpr)
			if path := literal(call.Args[0]); ok && strings.HasPrefix(path, "/") {
				routes = append(routes, adminRoute{strings.ToUpper(method.Sel.Name), path})
			}
			return true
		})
		return false
	})
	return routes
}

func literal(e ast.Expr) string {
	l, ok := e.(*ast.BasicLit)
	if !ok || l.Kind != token.STRING {
		return ""
	}
	s, _ := strconv.Unquote(l.Value)
	return s
}

// What someone who is not an Owner may change or read. Everything else in the console is refused, so adding a
// line here is a decision about access and not a way to make the test pass.
var (
	adminMayWrite = []string{
		"PATCH /models/{name}/pricing", "PUT /models/{name}", "DELETE /models/{name}",
		"POST /keys", "DELETE /keys/{id}", "POST /keys/{id}/rotate", "POST /keys/{id}/remove",
		"POST /policies/preview", "PUT /policies", "DELETE /policies", "POST /role-preview",
		"DELETE /worker-access/{id}", "PUT /workers/{id}/instructions", "POST /jobs/{id}/pause", "DELETE /jobs/{id}",
		// Both only calculate: nothing is stored or sent to a machine.
		"POST /infrastructure/placement-plan", "POST /infrastructure/deployment-wizard/preview",
	}
	viewerMayRead = []string{
		"GET /me", "GET /overview", "GET /analytics", "GET /models", "GET /connectors", "GET /builtin-connectors",
		"GET /requests", "GET /requests/{id}", "GET /requests/{id}/payload",
	}
)

func TestOnlyOwnersCommandMachines(t *testing.T) {
	var reached atomic.Int32
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached.Add(1)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer controller.Close()
	t.Setenv("QUEEN_INFRASTRUCTURE_URL", controller.URL)
	t.Setenv("QUEEN_INFRASTRUCTURE_TOKEN", strings.Repeat("m", 32))
	m := newOIDCMock(t)
	f := ssoFixture(t, m)
	f.explicitRoles = true
	person := func(subject, group string) *http.Client {
		t.Helper()
		m.setSubject(subject)
		m.setGroups(group)
		client, status := oidcLogin(t, f, m)
		if status != http.StatusSeeOther {
			t.Fatal(subject, "sign-in", status)
		}
		return client
	}
	viewer, admin, owner := person("viewer", "/staff"), person("admin", "/org-admins"), person("owner", "/org-owners")
	service := m.sign(t, map[string]any{"sub": "sa-ai-service", "azp": "ai-service"})

	routes := adminRoutes(t)
	infrastructureWrites := 0
	for _, route := range routes {
		path := "/admin/api" + routeParameter.ReplaceAllString(route.path, "x")
		write := route.method != http.MethodGet
		refused := func(who string, status int) {
			t.Helper()
			if status != http.StatusForbidden && status != http.StatusUnauthorized {
				t.Errorf("%s may use %s: %d", who, route, status)
			}
			if n := reached.Swap(0); n != 0 {
				t.Errorf("%s reached the controller through %s", who, route)
			}
		}
		if !slices.Contains(viewerMayRead, route.String()) {
			status, _ := ownerCall(t, f, viewer, route.method, path, "{}")
			refused("a viewer", status)
		}
		status, _, _ := f.call(route.method, path, "", "{}", true)
		refused("someone not signed in", status)
		if !write {
			continue
		}
		if !slices.Contains(adminMayWrite, route.String()) {
			status, _ := ownerCall(t, f, admin, route.method, path, "{}")
			refused("an admin", status)
			status, _, _ = f.call(route.method, path, service, "{}", false)
			refused("a service token", status)
		}
		// Another site can make an Owner's browser send a request, but not with the console's own header.
		req, _ := http.NewRequest(route.method, f.server.URL+path, strings.NewReader("{}"))
		resp, err := owner.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		refused("a page on another site", resp.StatusCode)

		if strings.HasPrefix(route.path, "/infrastructure/") {
			infrastructureWrites++
			if status, body := ownerCall(t, f, owner, route.method, path, "{}"); status == http.StatusForbidden || status == http.StatusUnauthorized {
				t.Errorf("an owner is refused %s: %d %s", route, status, body)
			}
			reached.Store(0)
		}
	}
	// Guards the reading of the router: an empty list would pass everything above.
	if infrastructureWrites < 30 || len(routes) < 100 {
		t.Fatalf("found only %d routes, %d of them infrastructure writes", len(routes), infrastructureWrites)
	}
	for _, listed := range append(slices.Clone(adminMayWrite), viewerMayRead...) {
		if !slices.ContainsFunc(routes, func(r adminRoute) bool { return r.String() == listed }) {
			t.Errorf("%s is listed but no longer exists", listed)
		}
	}
}
