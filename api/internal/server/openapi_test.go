package server

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/kubespaces-io/kubespaces/api/internal/config"
	"sigs.k8s.io/yaml"
)

type openAPISchema struct {
	Ref                  string `json:"$ref"`
	AdditionalProperties *bool  `json:"additionalProperties"`
}

type openAPIOperation struct {
	RequestBody struct {
		Content map[string]struct {
			Schema openAPISchema `json:"schema"`
		} `json:"content"`
	} `json:"requestBody"`
	Responses map[string]struct {
		Ref string `json:"$ref"`
	} `json:"responses"`
}

func TestOpenAPIRoutesMatchRouter(t *testing.T) {
	file, err := os.ReadFile("../../openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Paths      map[string]map[string]json.RawMessage `json:"paths"`
		Components struct {
			Schemas map[string]openAPISchema `json:"schemas"`
		} `json:"components"`
	}
	if err := yaml.Unmarshal(file, &spec); err != nil {
		t.Fatalf("read OpenAPI spec: %v", err)
	}

	routes := map[string]bool{}
	server := New(nil, nil, nil, func(next http.Handler) http.Handler { return next }, config.TenantResourceDefaults{})
	if err := chi.Walk(server.Router().(chi.Routes), func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		// chi uses both forms of the trailing slash for a mounted "/" handler.
		if route != "/" {
			route = strings.TrimSuffix(route, "/")
		}
		routes[method+" "+route] = true
		return nil
	}); err != nil {
		t.Fatalf("walk router: %v", err)
	}

	operations := map[string]bool{}
	jsonOperations := 0
	for path, entry := range spec.Paths {
		for method, raw := range entry {
			switch method {
			case "get", "put", "post", "delete", "options", "head", "patch", "trace":
			default:
				continue // Path-level parameters and other non-operation fields.
			}
			key := strings.ToUpper(method) + " " + path
			operations[key] = true
			if !routes[key] {
				t.Errorf("documented operation has no router entry: %s", key)
			}
			var operation openAPIOperation
			if err := json.Unmarshal(raw, &operation); err != nil {
				t.Fatalf("read %s: %v", key, err)
			}
			rateLimited, documented := operation.Responses["429"]
			if strings.HasPrefix(path, "/api/v1/") {
				if rateLimited.Ref != "#/components/responses/RateLimited" {
					t.Errorf("authenticated operation lacks the shared 429 response: %s", key)
				}
			} else if documented {
				t.Errorf("public operation incorrectly documents a 429 rate-limit response: %s", key)
			}
			if input, ok := operation.RequestBody.Content["application/json"]; ok {
				jsonOperations++
				if operation.Responses["413"].Ref != "#/components/responses/RequestTooLarge" {
					t.Errorf("JSON request operation lacks the shared 413 response: %s", key)
				}
				const prefix = "#/components/schemas/"
				schema := input.Schema
				if name, ok := strings.CutPrefix(schema.Ref, prefix); ok {
					var found bool
					schema, found = spec.Components.Schemas[name]
					if !found {
						t.Errorf("JSON request operation has an unresolved schema: %s (%s)", key, name)
					}
				}
				if schema.AdditionalProperties == nil || *schema.AdditionalProperties {
					t.Errorf("JSON request schema does not reject unknown object properties: %s", key)
				}
			}
		}
	}
	for route := range routes {
		if !operations[route] {
			t.Errorf("router entry missing from the OpenAPI spec: %s", route)
		}
	}
	t.Logf("checked %d router operations, %d with JSON input", len(routes), jsonOperations)
}
