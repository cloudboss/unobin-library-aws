package scenario

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/cloudboss/unobin/pkg/encrypters"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/cloudboss/unobin/pkg/sdk/encrypt"
	"github.com/cloudboss/unobin/pkg/sdk/state"
	localstate "github.com/cloudboss/unobin/pkg/state/local"
)

const (
	DefaultStack            = "config"
	AllowUnencryptedPlanArg = "--allow-unencrypted-plan"
)

type Factory struct {
	Dir  string
	Name string
}

func StateRoot(buildDir string) string {
	return filepath.Join(buildDir, ".unobin", "state")
}

func OpenStore(buildDir, name string) (*localstate.Store, error) {
	if buildDir == "" {
		return nil, errors.New("scenario build directory is required")
	}
	if name == "" {
		return nil, errors.New("scenario name is required")
	}
	return localstate.NewStore(StateRoot(buildDir), name, DefaultStack, encrypters.Noop{})
}

func CurrentSnapshot(ctx context.Context, buildDir, name string) (*state.Snapshot, error) {
	store, err := OpenStore(buildDir, name)
	if err != nil {
		return nil, err
	}
	return store.Current(ctx)
}

func SaveSnapshot(
	ctx context.Context, buildDir, name string, snapshot *state.Snapshot,
) error {
	store, err := OpenStore(buildDir, name)
	if err != nil {
		return err
	}
	rev, err := store.Write(ctx, snapshot)
	if err != nil {
		return err
	}
	return store.SetCurrent(ctx, rev)
}

func SealPlan(ctx context.Context, plan *runtime.Plan) ([]byte, error) {
	return runtime.SealPlan(ctx, plan, encrypters.Noop{})
}

func WritePlanFile(ctx context.Context, path string, plan *runtime.Plan) error {
	body, err := SealPlan(ctx, plan)
	if err != nil {
		return err
	}
	return os.WriteFile(path, body, 0o600)
}

func OpenPlan(ctx context.Context, body []byte) (*runtime.PlanFile, error) {
	return runtime.OpenPlan(ctx, body,
		func(_ context.Context, ref *runtime.StateRef) (encrypt.Encrypter, error) {
			if ref != nil && ref.Name != encrypters.NoopName {
				return nil, fmt.Errorf("unsupported plan encrypter %s", ref.Name)
			}
			return encrypters.Noop{}, nil
		})
}

func OpenPlanFile(ctx context.Context, path string) (*runtime.PlanFile, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read plan %s: %w", path, err)
	}
	plan, err := OpenPlan(ctx, body)
	if err != nil {
		return nil, fmt.Errorf("open plan %s: %w", path, err)
	}
	return plan, nil
}

func ApplyArgs(planPath string) []string {
	return []string{"apply", AllowUnencryptedPlanArg, planPath}
}

func (f Factory) CurrentSnapshot(ctx context.Context) (*state.Snapshot, error) {
	return CurrentSnapshot(ctx, f.Dir, f.Name)
}

func (f Factory) Run(ctx context.Context, args ...string) error {
	if f.Dir == "" {
		return errors.New("scenario build directory is required")
	}
	if f.Name == "" {
		return errors.New("scenario name is required")
	}
	cmd := exec.CommandContext(ctx, filepath.Join(f.Dir, f.Name), args...)
	cmd.Dir = f.Dir
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("scenario %s %v: %w\n%s", f.Name, args, err, output)
	}
	return nil
}

func (f Factory) Pin(ctx context.Context, configPath string) error {
	return f.Run(ctx, "pin", "-c", configPath)
}

func (f Factory) Plan(ctx context.Context, configPath, planPath string) error {
	return f.Run(ctx, "plan", "-c", configPath, "-o", planPath)
}

func (f Factory) Apply(ctx context.Context, planPath string) error {
	return f.Run(ctx, ApplyArgs(planPath)...)
}

func (f Factory) PlanAndOpen(
	ctx context.Context, configPath, planPath string,
) (*runtime.PlanFile, error) {
	if err := f.Plan(ctx, configPath, planPath); err != nil {
		return nil, err
	}
	resolved := planPath
	if !filepath.IsAbs(resolved) {
		resolved = filepath.Join(f.Dir, resolved)
	}
	return OpenPlanFile(ctx, resolved)
}

func (f Factory) StageConfig(subdir string, contents []byte) (string, error) {
	if f.Dir == "" {
		return "", errors.New("scenario build directory is required")
	}
	dir := filepath.Join(f.Dir, subdir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	rel := filepath.Join(subdir, "config.ub")
	if err := os.WriteFile(filepath.Join(f.Dir, rel), contents, 0o600); err != nil {
		return "", err
	}
	return rel, nil
}

func (f Factory) ApplyConfig(
	ctx context.Context, subdir string, contents []byte, planPath string,
) (*runtime.PlanFile, error) {
	configPath, err := f.StageConfig(subdir, contents)
	if err != nil {
		return nil, err
	}
	if err := f.Pin(ctx, configPath); err != nil {
		return nil, err
	}
	plan, err := f.PlanAndOpen(ctx, configPath, planPath)
	if err != nil {
		return nil, err
	}
	if err := f.Apply(ctx, planPath); err != nil {
		return nil, err
	}
	return plan, nil
}
