package gpucontrol

import (
	"strings"
	"testing"
)

func TestParseTuneProfileFormats(t *testing.T) {
	cases := []struct {
		name       string
		raw        string
		wantWatts  int
		wantFan    string
		wantFanPct int
		wantCoreO  int
		wantMemO   int
		wantCoreL  int
		wantMemL   int
	}{
		{
			name:      "lolMiner style offsets and fan",
			raw:       "--coff 150 --cclk 1470 --mclk 5001 --moff 1500 --pl 150 --fan 70",
			wantWatts: 150, wantFan: "manual", wantFanPct: 70,
			wantCoreO: 150, wantMemO: 1500, wantCoreL: 1470, wantMemL: 5001,
		},
		{
			name:      "rigel style lock flags",
			raw:       "--lock-cclock 1470 --lock-mclock 5001 --cclock 150 --mclock 750 --pl 150",
			wantWatts: 150, wantCoreO: 150, wantMemO: 750, wantCoreL: 1470, wantMemL: 5001,
		},
		{
			name:      "key value auto fan and newlines",
			raw:       "pl=150\ncclk=1470\tmclk=5001 fan=auto",
			wantWatts: 150, wantFan: "auto", wantCoreL: 1470, wantMemL: 5001,
		},
		{
			name:      "quoted values and equals form",
			raw:       "--pl=\"150\" --cclk=1470 --moff=-200",
			wantWatts: 150, wantMemO: -200, wantCoreL: 1470,
		},
		{
			name:      "SRBMiner gpu prefix aliases",
			raw:       "--gpu-plimit0 150 --gpu-coffset0 120 --gpu-cclock0 1470 --gpu-moffset0 1400 --gpu-mclock0 5001",
			wantWatts: 150, wantCoreO: 120, wantMemO: 1400, wantCoreL: 1470, wantMemL: 5001,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseTuneProfile(tc.raw)
			if err != nil {
				t.Fatalf("ParseTuneProfile(%q): %v", tc.raw, err)
			}
			if ptrInt(got.Watts) != tc.wantWatts {
				t.Fatalf("watts = %v want %d", ptrInt(got.Watts), tc.wantWatts)
			}
			if got.FanMode != tc.wantFan {
				t.Fatalf("fan mode = %q want %q", got.FanMode, tc.wantFan)
			}
			if ptrInt(got.FanPercent) != tc.wantFanPct {
				t.Fatalf("fan pct = %v want %d", ptrInt(got.FanPercent), tc.wantFanPct)
			}
			if ptrInt(got.CoreOffsetMHz) != tc.wantCoreO {
				t.Fatalf("core offset = %v want %d", ptrInt(got.CoreOffsetMHz), tc.wantCoreO)
			}
			if ptrInt(got.MemOffsetMHz) != tc.wantMemO {
				t.Fatalf("mem offset = %v want %d", ptrInt(got.MemOffsetMHz), tc.wantMemO)
			}
			if ptrInt(got.CoreClockLockMHz) != tc.wantCoreL {
				t.Fatalf("core lock = %v want %d", ptrInt(got.CoreClockLockMHz), tc.wantCoreL)
			}
			if ptrInt(got.MemClockLockMHz) != tc.wantMemL {
				t.Fatalf("mem lock = %v want %d", ptrInt(got.MemClockLockMHz), tc.wantMemL)
			}
		})
	}
}

func TestParseTuneProfileRejectsInvalid(t *testing.T) {
	bad := []string{
		"",
		"   ",
		"--pl",
		"--pl abc",
		"--unknown 123",
		"--coff 150 --cclk 1470 --fan 200 --bogus 1",
		"--pl \"150",
		"150",
	}
	for _, raw := range bad {
		if _, err := ParseTuneProfile(raw); err == nil {
			t.Fatalf("ParseTuneProfile(%q) unexpectedly succeeded", raw)
		}
	}
}

func TestResolveAndValidateTuneProfileParams(t *testing.T) {
	resolved, err := ResolveOperationParams(ActionTuneProfile, OperationParams{ProfileText: "--cclk 1470 --mclk 5001 --pl 150"})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if resolved.ProfileText != "" || resolved.Watts == nil || *resolved.Watts != 150 ||
		resolved.CoreClockLockMHz == nil || *resolved.CoreClockLockMHz != 1470 ||
		resolved.MemClockLockMHz == nil || *resolved.MemClockLockMHz != 5001 {
		t.Fatalf("resolved params: %+v", resolved)
	}
	if err := ValidateParams(ActionTuneProfile, resolved); err != nil {
		t.Fatalf("validate resolved: %v", err)
	}
	if err := ValidateParams(ActionTuneProfile, OperationParams{ProfileText: "--cclk 1470 --pl 150"}); err != nil {
		t.Fatalf("validate raw profile: %v", err)
	}
	// Mixed raw text and structured fields rejected.
	if _, err := ResolveOperationParams(ActionTuneProfile, OperationParams{
		ProfileText: "--pl 150", CoreClockLockMHz: intPtr(1470),
	}); err == nil {
		t.Fatal("mixed profile_text and structured fields accepted")
	}
	// profile_text is only accepted for tune_profile.
	if _, err := ResolveOperationParams(ActionTuneClocks, OperationParams{ProfileText: "--cclk 1470"}); err == nil {
		t.Fatal("profile_text accepted for tune_clocks")
	}
	if err := ValidateParams(ActionTuneClocks, OperationParams{ProfileText: "--cclock 100"}); err == nil {
		t.Fatal("ValidateParams accepted profile_text for tune_clocks")
	}
	// Profile with only unsupported/out-of-range values fails validation.
	if err := ValidateParams(ActionTuneProfile, OperationParams{ProfileText: "--pl 10"}); err == nil {
		t.Fatal("out of range watts accepted")
	}
	// New lock bounds in TuningApplyRequest.
	if err := ValidateTuningApplyRequest(TuningApplyRequest{DeviceID: "nvidia:0", CoreClockLockMHz: int64Ptr(1470), MemClockLockMHz: int64Ptr(5001)}); err != nil {
		t.Fatalf("valid lock request: %v", err)
	}
	if err := ValidateTuningApplyRequest(TuningApplyRequest{DeviceID: "nvidia:0", CoreClockLockMHz: int64Ptr(100)}); err == nil {
		t.Fatal("core lock below minimum accepted")
	}
	if err := ValidateTuningApplyRequest(TuningApplyRequest{DeviceID: "nvidia:0", MemClockLockMHz: int64Ptr(20000)}); err == nil {
		t.Fatal("mem lock above maximum accepted")
	}
	// Normalize targets accepts tune_profile device targets only.
	if _, err := NormalizeTargets(ActionTuneProfile, []Target{{HostID: testHost, DeviceID: testDevice}}); err != nil {
		t.Fatalf("normalize tune_profile targets: %v", err)
	}
	if _, err := NormalizeTargets(ActionTuneProfile, []Target{{HostID: testHost, MinerID: testMiner}}); err == nil || !strings.Contains(err.Error(), "device_id") {
		t.Fatalf("tune_profile miner target err = %v", err)
	}
}

func ptrInt(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func int64Ptr(v int64) *int64 { return &v }
