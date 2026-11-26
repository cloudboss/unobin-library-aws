package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	if os.Getenv("ECR_VERIFY_TEST_COMMAND") == "1" {
		os.Exit(runTestCommand())
	}
	os.Exit(m.Run())
}

func runTestCommand() int {
	want := []string{"plan", "-c", os.Getenv("ECR_VERIFY_TEST_CONFIG"), "-o", "noop.json"}
	if fmt.Sprint(os.Args[1:]) != fmt.Sprint(want) {
		fmt.Fprintf(os.Stderr, "arguments = %v, want %v", os.Args[1:], want)
		return 1
	}
	dir, err := os.Getwd()
	if err != nil || dir != os.Getenv("VERIFY_BUILD_DIR") {
		fmt.Fprintf(os.Stderr, "working directory = %q: %v", dir, err)
		return 1
	}
	body, err := os.ReadFile("expected.plan")
	if err == nil {
		err = os.WriteFile("noop.json", body, 0o600)
	}
	if err != nil {
		fmt.Fprint(os.Stderr, err)
		return 1
	}
	return 0
}

func noOpSteps() []*runtime.PlanStep {
	return []*runtime.PlanStep{
		{Address: "library-config.ecr", Kind: runtime.NodeLibraryConfig,
			Decision: runtime.DecisionEval},
		{Address: "resource.scanning", Kind: runtime.NodeResource,
			Decision: runtime.DecisionNoOp},
		{Address: "output.configuration", Kind: runtime.NodeOutput,
			Decision: runtime.DecisionEval},
	}
}

func writeTestPlan(t *testing.T, path string, steps []*runtime.PlanStep) {
	t.Helper()
	body, err := runtime.SealPlan(&runtime.Plan{Steps: steps}, encrypters.Noop{})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, body, 0o600))
}

func TestCheckNoOpPlan(t *testing.T) {
	tests := []struct {
		name    string
		steps   []*runtime.PlanStep
		wantErr string
	}{
		{name: "resource NoOp beside evaluations", steps: noOpSteps()},
		{name: "empty plan", wantErr: "missing resource.scanning"},
		{name: "evaluations only", steps: noOpSteps()[:1],
			wantErr: "missing resource.scanning"},
		{name: "duplicate resource", steps: append(noOpSteps(), noOpSteps()[1]),
			wantErr: "duplicate resource.scanning"},
		{name: "unexpected resource", steps: append(noOpSteps(), &runtime.PlanStep{
			Address: "resource.other", Kind: runtime.NodeResource, Decision: runtime.DecisionNoOp,
		}), wantErr: "unexpected resource"},
		{name: "wrong resource kind", steps: []*runtime.PlanStep{{
			Address: "resource.scanning", Kind: runtime.NodeOutput, Decision: runtime.DecisionEval,
		}}, wantErr: "missing resource.scanning"},
	}
	for _, decision := range []runtime.Decision{
		runtime.DecisionCreate, runtime.DecisionUpdate, runtime.DecisionReplace,
		runtime.DecisionDestroy, runtime.DecisionRead, "",
	} {
		steps := noOpSteps()
		steps[1].Decision = decision
		tests = append(tests, struct {
			name    string
			steps   []*runtime.PlanStep
			wantErr string
		}{name: "resource decision " + string(decision), steps: steps, wantErr: "want no-op"})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "noop.json")
			writeTestPlan(t, path, tt.steps)
			err := checkNoOpPlan(path)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestVerifyCloudConfiguration(t *testing.T) {
	for _, phase := range []string{"applied", "updated", "destroyed"} {
		t.Run(phase, func(t *testing.T) {
			response := `{"registryId":"123456789012",` +
				`"scanningConfiguration":{"scanType":"BASIC","rules":[]}}`
			if phase == "applied" {
				response = `{"registryId":"123456789012",` +
					`"scanningConfiguration":{"scanType":"ENHANCED","rules":[` +
					`{"scanFrequency":"CONTINUOUS_SCAN","repositoryFilters":[{"filter":"unobin-*",` +
					`"filterType":"WILDCARD"}]}]}}`
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "AmazonEC2ContainerRegistry_V20150921.GetRegistryScanningConfiguration",
					r.Header.Get("X-Amz-Target"))
				w.Header().Set("Content-Type", "application/x-amz-json-1.1")
				_, _ = w.Write([]byte(response))
			}))
			defer server.Close()
			t.Setenv("AWS_ACCESS_KEY_ID", "test")
			t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
			t.Setenv("AWS_REGION", "us-east-1")
			t.Setenv("AWS_ENDPOINT_URL", server.URL)
			if phase == "destroyed" {
				require.NoError(t, verify(t.Context(), phase))
				return
			}
			build := t.TempDir()
			binary, err := os.Executable()
			require.NoError(t, err)
			require.NoError(t, os.Symlink(binary,
				filepath.Join(build, "ecr-registry-scanning-configuration")))
			writeTestPlan(t, filepath.Join(build, "expected.plan"), noOpSteps())
			t.Setenv("VERIFY_BUILD_DIR", build)
			t.Setenv("ECR_VERIFY_TEST_COMMAND", "1")
			config := "config.ub"
			if phase == "updated" {
				config = "update/config.ub"
			}
			t.Setenv("ECR_VERIFY_TEST_CONFIG", config)
			require.NoError(t, verify(t.Context(), phase))
			response = `{"registryId":"123456789012",` +
				`"scanningConfiguration":{"scanType":"FUTURE","rules":[]}}`
			require.ErrorContains(t, verify(t.Context(), phase), "unexpected scanning configuration")
		})
	}
}
