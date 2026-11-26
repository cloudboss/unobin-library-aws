package ecr

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	api "github.com/aws/aws-sdk-go-v2/service/ecr"
	"github.com/aws/aws-sdk-go-v2/service/ecr/types"
	"github.com/cloudboss/unobin/pkg/runtime"
	"github.com/stretchr/testify/require"
)

type scanningFake struct {
	calls        []string
	puts         []*api.PutRegistryScanningConfigurationInput
	reads        []*api.GetRegistryScanningConfigurationOutput
	readErrors   []error
	putErrors    []error
	cancel       context.CancelFunc
	cleanup      context.Context
	cleanupError error
}

func (f *scanningFake) GetRegistryScanningConfiguration(_ context.Context,
	in *api.GetRegistryScanningConfigurationInput, _ ...func(*api.Options),
) (*api.GetRegistryScanningConfigurationOutput, error) {
	if *in != (api.GetRegistryScanningConfigurationInput{}) {
		panic("get must be empty")
	}
	index := 0
	for _, call := range f.calls {
		if call == "get" {
			index++
		}
	}
	f.calls = append(f.calls, "get")
	var err error
	if index < len(f.readErrors) {
		err = f.readErrors[index]
	}
	if index < len(f.reads) {
		return f.reads[index], err
	}
	return nil, err
}
func (f *scanningFake) PutRegistryScanningConfiguration(ctx context.Context,
	in *api.PutRegistryScanningConfigurationInput, _ ...func(*api.Options),
) (*api.PutRegistryScanningConfigurationOutput, error) {
	f.calls = append(f.calls, "put")
	f.puts = append(f.puts, in)
	if len(f.puts) == 1 && f.cancel != nil {
		f.cancel()
	}
	if len(f.puts) > 1 {
		f.cleanup, f.cleanupError = ctx, ctx.Err()
	}
	if len(f.puts) <= len(f.putErrors) {
		return nil, f.putErrors[len(f.puts)-1]
	}
	return &api.PutRegistryScanningConfigurationOutput{}, nil
}
func scanningDesired(scanType string) RegistryScanningConfigurationResource {
	rules := []RegistryScanningRule{{ScanFrequency: "CONTINUOUS_SCAN",
		RepositoryFilters: []ScanningRepositoryFilter{{Filter: "app/*", FilterType: "WILDCARD"}}}}
	return RegistryScanningConfigurationResource{ScanType: scanType, Rules: &rules}
}
func scanningIdentity() *RegistryScanningConfigurationResourceOutput {
	return &RegistryScanningConfigurationResourceOutput{
		RegistryID: "123456789012", Region: "us-east-1",
	}
}
func scanningDescription(r RegistryScanningConfigurationResource,
) *api.GetRegistryScanningConfigurationOutput {
	in := prepareScanningPut(r)
	return &api.GetRegistryScanningConfigurationOutput{RegistryId: aws.String("123456789012"),
		ScanningConfiguration: &types.RegistryScanningConfiguration{
			ScanType: in.ScanType, Rules: in.Rules,
		}}
}
func TestScanningRequest(t *testing.T) {
	desired := scanningDesired("ENHANCED")
	require.Equal(t, &api.PutRegistryScanningConfigurationInput{ScanType: "ENHANCED",
		Rules: []types.RegistryScanningRule{{ScanFrequency: "CONTINUOUS_SCAN",
			RepositoryFilters: []types.ScanningRepositoryFilter{{Filter: aws.String("app/*"),
				FilterType: "WILDCARD"}}}}}, prepareScanningPut(desired))
	for _, rules := range []*[]RegistryScanningRule{nil, new([]RegistryScanningRule),
		new([]RegistryScanningRule{})} {
		require.Equal(t, &api.PutRegistryScanningConfigurationInput{ScanType: "BASIC",
			Rules: []types.RegistryScanningRule{}},
			prepareScanningPut(RegistryScanningConfigurationResource{ScanType: "BASIC", Rules: rules}))
	}
	require.Empty(t, prepareScanningPut(RegistryScanningConfigurationResource{}).ScanType)
}
func TestScanningCreateAndRestore(t *testing.T) {
	desired, old := scanningDesired("ENHANCED"), scanningDesired("FUTURE")
	(*old.Rules)[0].ScanFrequency = "FUTURE_FREQUENCY"
	(*old.Rules)[0].RepositoryFilters[0].FilterType = "FUTURE_FILTER"
	observed := scanningDesired("REMOTE")
	fake := &scanningFake{reads: []*api.GetRegistryScanningConfigurationOutput{
		scanningDescription(old), scanningDescription(observed)}}
	out, err := desired.createScanning(t.Context(), fake, scanningIdentity())
	require.NoError(t, err)
	require.Equal(t, "REMOTE", out.ScanningConfiguration.ScanType)
	require.Equal(t, *observed.Rules, out.ScanningConfiguration.Rules)
	require.Equal(t, []string{"get", "put", "get"}, fake.calls)
	require.Equal(t, []*api.PutRegistryScanningConfigurationInput{prepareScanningPut(desired)},
		fake.puts)
	failure, cleanupFailure := errors.New("read failure"), errors.New("restore failure")
	for _, reason := range []string{"read", "nil", "nested", "identity", "cancel", "cleanup"} {
		t.Run(reason, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			fake := &scanningFake{reads: []*api.GetRegistryScanningConfigurationOutput{
				scanningDescription(old), nil}, readErrors: []error{nil, failure}}
			switch reason {
			case "nil":
				fake.readErrors[1] = nil
			case "nested":
				fake.readErrors[1] = nil
				fake.reads[1] = &api.GetRegistryScanningConfigurationOutput{}
			case "identity":
				fake.readErrors[1] = nil
				fake.reads[1] = scanningDescription(desired)
				fake.reads[1].RegistryId = aws.String("999999999999")
			case "cancel":
				fake.cancel = cancel
				fake.readErrors[1] = context.Canceled
			case "cleanup":
				fake.putErrors = []error{nil, cleanupFailure}
			}
			out, err := desired.createScanning(ctx, fake, scanningIdentity())
			require.Nil(t, out)
			require.Error(t, err)
			if reason == "read" || reason == "cleanup" {
				require.ErrorIs(t, err, failure)
			}
			if reason == "cleanup" {
				require.ErrorIs(t, err, cleanupFailure)
			}
			if reason == "cancel" {
				require.ErrorIs(t, err, context.Canceled)
			}
			require.Equal(t, []string{"get", "put", "get", "put"}, fake.calls)
			require.Equal(t, []*api.PutRegistryScanningConfigurationInput{
				prepareScanningPut(desired), prepareScanningPut(old)},
				fake.puts)
			require.NoError(t, fake.cleanupError)
			deadline, ok := fake.cleanup.Deadline()
			require.True(t, ok)
			require.WithinDuration(t, time.Now().Add(2*time.Minute), deadline, time.Second)
		})
	}
	for _, stage := range []string{"snapshot", "malformed", "put"} {
		fake := &scanningFake{reads: []*api.GetRegistryScanningConfigurationOutput{
			scanningDescription(old),
		}}
		switch stage {
		case "snapshot":
			fake.readErrors = []error{failure}
		case "malformed":
			fake.reads[0] = &api.GetRegistryScanningConfigurationOutput{}
		case "put":
			fake.putErrors = []error{failure}
		}
		_, err := desired.createScanning(t.Context(), fake, scanningIdentity())
		require.Error(t, err)
		if stage == "put" {
			require.Equal(t, []string{"get", "put"}, fake.calls)
		} else {
			require.Equal(t, []string{"get"}, fake.calls)
			require.Empty(t, fake.puts)
		}
	}
}
func TestScanningRead(t *testing.T) {
	failure := &types.InvalidParameterException{Message: aws.String("denied")}
	_, err := readScanning(t.Context(),
		&scanningFake{readErrors: []error{failure}}, scanningIdentity())
	require.ErrorIs(t, err, failure)
	_, err = readScanning(t.Context(),
		&scanningFake{}, scanningIdentity())
	require.ErrorIs(t, err, runtime.ErrNotFound)
	_, err = readScanning(t.Context(),
		&scanningFake{reads: []*api.GetRegistryScanningConfigurationOutput{{}}},
		scanningIdentity())
	require.ErrorContains(t, err, "scanning configuration")
	basic := RegistryScanningConfigurationResource{ScanType: "BASIC"}
	out, err := readScanning(t.Context(),
		&scanningFake{reads: []*api.GetRegistryScanningConfigurationOutput{
			scanningDescription(basic)}}, scanningIdentity())
	require.NoError(t, err)
	require.Equal(t,
		&RegistryScanningConfiguration{ScanType: "BASIC", Rules: []RegistryScanningRule{}},
		out.ScanningConfiguration)
}
func TestScanningUpdateDriftRemovalAndFallback(t *testing.T) {
	desired, drift := scanningDesired("ENHANCED"), scanningDesired("BASIC")
	output := func(r RegistryScanningConfigurationResource,
	) *RegistryScanningConfigurationResourceOutput {
		out, err := readScanning(t.Context(),
			&scanningFake{reads: []*api.GetRegistryScanningConfigurationOutput{
				scanningDescription(r)}}, scanningIdentity())
		require.NoError(t, err)
		return out
	}
	for _, observed := range []*RegistryScanningConfigurationResourceOutput{
		nil, output(desired), output(drift),
	} {
		fake := &scanningFake{reads: []*api.GetRegistryScanningConfigurationOutput{
			scanningDescription(desired),
		}}
		_, err := desired.updateScanning(t.Context(), fake, scanningIdentity(), scanningPrior{
			Outputs: output(desired), Observed: observed})
		require.NoError(t, err)
		if observed != nil && observed.ScanningConfiguration.ScanType == "BASIC" {
			require.Equal(t, []*api.PutRegistryScanningConfigurationInput{prepareScanningPut(desired)},
				fake.puts)
		} else {
			require.Empty(t, fake.calls)
		}
	}
	empty := RegistryScanningConfigurationResource{ScanType: "BASIC"}
	fake := &scanningFake{reads: []*api.GetRegistryScanningConfigurationOutput{
		scanningDescription(empty),
	}}
	_, err := empty.updateScanning(t.Context(), fake, scanningIdentity(),
		scanningPrior{Outputs: output(desired)})
	require.NoError(t, err)
	require.Equal(t, []*api.PutRegistryScanningConfigurationInput{prepareScanningPut(empty)},
		fake.puts)
}
