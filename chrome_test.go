//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPatchLocalStateBytes_PreservesKeysAndPatchesGlicRecursively(t *testing.T) {
	input := `{
		"variations_country": "ru",
		"variations_permanent_consistency_country": ["155.0.7000.1", "ru"],
		"intl": {
			"app_locale": "ru",
			"selected_languages": "ru,en-US"
		},
		"profile": {
			"info_cache": {
				"Default": {
					"name": "Person 1",
					"is_glic_eligible": false
				},
				"Profile 1": {
					"name": "Work"
				}
			}
		},
		"nested_array": [
			{"is_glic_eligible": false}
		],
		"browser": {
			"last_redirect_origin": "https://example.com/?a=1&b=2"
		},
		"large_timestamp": 13384512345678901
	}`

	out, res, err := patchLocalStateBytes([]byte(input))
	if err != nil {
		t.Fatalf("patchLocalStateBytes failed: %v", err)
	}

	if res.VariationsCountry != "us" || res.ConsistencyCountry != "us" || res.ConsistencyVersion != "155.0.7000.1" || res.AppLocale != "en-US" {
		t.Fatalf("unexpected PatchResult: %+v", res)
	}
	if res.GlicProfilesPatched != 2 {
		t.Errorf("GlicProfilesPatched = %d, want 2", res.GlicProfilesPatched)
	}
	if res.GlicFlagsPatched != 3 {
		t.Errorf("GlicFlagsPatched = %d, want 3 (Default + Profile 1 + nested_array)", res.GlicFlagsPatched)
	}

	dec := json.NewDecoder(bytes.NewReader(out))
	dec.UseNumber()
	var parsed map[string]any
	if err := dec.Decode(&parsed); err != nil {
		t.Fatalf("failed to decode patched JSON: %v", err)
	}

	if parsed["variations_country"] != "us" {
		t.Errorf("variations_country = %v, want us", parsed["variations_country"])
	}

	arr, ok := parsed["variations_permanent_consistency_country"].([]any)
	if !ok || len(arr) != 2 || arr[0] != "155.0.7000.1" || arr[1] != "us" {
		t.Errorf("variations_permanent_consistency_country = %#v, want [155.0.7000.1 us]", parsed["variations_permanent_consistency_country"])
	}

	intl, ok := parsed["intl"].(map[string]any)
	if !ok || intl["app_locale"] != "en-US" || intl["selected_languages"] != "ru,en-US" {
		t.Errorf("intl = %#v, want app_locale=en-US and preserved selected_languages", parsed["intl"])
	}

	infoCache := parsed["profile"].(map[string]any)["info_cache"].(map[string]any)
	if infoCache["Default"].(map[string]any)["is_glic_eligible"] != true {
		t.Errorf("Default is_glic_eligible != true")
	}
	if infoCache["Profile 1"].(map[string]any)["is_glic_eligible"] != true {
		t.Errorf("Profile 1 is_glic_eligible was not added as true")
	}
	nestedArr := parsed["nested_array"].([]any)
	if nestedArr[0].(map[string]any)["is_glic_eligible"] != true {
		t.Errorf("nested_array[0].is_glic_eligible != true")
	}

	if num, ok := parsed["large_timestamp"].(json.Number); !ok || num.String() != "13384512345678901" {
		t.Errorf("large_timestamp = %#v, want 13384512345678901", parsed["large_timestamp"])
	}
}

func TestPatchLocalStateBytes_CreatesMissingFields(t *testing.T) {
	input := `{"other_key": true}`

	out, res, err := patchLocalStateBytes([]byte(input))
	if err != nil {
		t.Fatalf("patchLocalStateBytes failed: %v", err)
	}
	if res.ConsistencyVersion != "" {
		t.Errorf("ConsistencyVersion = %q, want empty", res.ConsistencyVersion)
	}

	var parsed map[string]any
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("failed to decode patched JSON: %v", err)
	}

	if parsed["other_key"] != true {
		t.Errorf("other_key was not preserved")
	}

	arr, ok := parsed["variations_permanent_consistency_country"].([]any)
	if !ok || len(arr) != 2 || arr[0] != "" || arr[1] != "us" {
		t.Errorf("variations_permanent_consistency_country = %#v, want [\"\" \"us\"]", parsed["variations_permanent_consistency_country"])
	}

	intl, ok := parsed["intl"].(map[string]any)
	if !ok || intl["app_locale"] != "en-US" {
		t.Errorf("intl = %#v, want app_locale=en-US", parsed["intl"])
	}
}

func TestReadOnlyBackupPatchUnlockAndRollback(t *testing.T) {
	dir := t.TempDir()
	localStatePath := filepath.Join(dir, "Local State")
	original := []byte(`{"variations_country":"ru","intl":{"app_locale":"ru"}}`)

	if err := os.WriteFile(localStatePath, original, 0600); err != nil {
		t.Fatalf("write original failed: %v", err)
	}

	// First backup creates the file
	bakPath, created, err := EnsureBackup(localStatePath)
	if err != nil {
		t.Fatalf("EnsureBackup #1 failed: %v", err)
	}
	if !created {
		t.Fatalf("expected backup to be created on first run")
	}

	// Patch file -> must set FILE_ATTRIBUTE_READONLY
	if _, err := PatchLocalState(localStatePath); err != nil {
		t.Fatalf("PatchLocalState #1 failed: %v", err)
	}
	ro, err := isReadOnly(localStatePath)
	if err != nil {
		t.Fatalf("isReadOnly failed: %v", err)
	}
	if !ro {
		t.Fatalf("expected Local State to be Read-Only after PatchLocalState")
	}

	// Re-running EnsureBackup and PatchLocalState on Read-Only file must succeed without Access Denied
	_, created2, err := EnsureBackup(localStatePath)
	if err != nil {
		t.Fatalf("EnsureBackup #2 failed: %v", err)
	}
	if created2 {
		t.Fatalf("expected second EnsureBackup not to overwrite existing backup")
	}
	if _, err := PatchLocalState(localStatePath); err != nil {
		t.Fatalf("PatchLocalState #2 on Read-Only file failed: %v", err)
	}

	// UnlockLocalState clears FILE_ATTRIBUTE_READONLY
	if err := UnlockLocalState(localStatePath); err != nil {
		t.Fatalf("UnlockLocalState failed: %v", err)
	}
	ro, err = isReadOnly(localStatePath)
	if err != nil {
		t.Fatalf("isReadOnly after unlock failed: %v", err)
	}
	if ro {
		t.Fatalf("expected Local State to be writable after UnlockLocalState")
	}

	// Lock again and verify RestoreBackup clears Read-Only and restores original
	if err := setReadOnly(localStatePath, true); err != nil {
		t.Fatalf("setReadOnly(true) failed: %v", err)
	}
	if _, err := RestoreBackup(localStatePath); err != nil {
		t.Fatalf("RestoreBackup on Read-Only file failed: %v", err)
	}
	ro, err = isReadOnly(localStatePath)
	if err != nil {
		t.Fatalf("isReadOnly after restore failed: %v", err)
	}
	if ro {
		t.Fatalf("expected Local State to be writable after RestoreBackup")
	}

	restored, err := os.ReadFile(localStatePath)
	if err != nil {
		t.Fatalf("read restored failed: %v", err)
	}
	if !bytes.Equal(restored, original) {
		t.Errorf("restored content mismatch:\ngot:  %s\nwant: %s", restored, original)
	}

	if _, err := os.Stat(bakPath); !os.IsNotExist(err) {
		t.Errorf("expected backup file to be deleted after restore")
	}

	// Second restore should report ErrBackupNotFound
	if _, err := RestoreBackup(localStatePath); !errors.Is(err, ErrBackupNotFound) {
		t.Errorf("second RestoreBackup err = %v, want ErrBackupNotFound", err)
	}
}

func TestChromeLaunchFlags(t *testing.T) {
	std := ChromeLaunchFlags(false)
	wantStd := []string{
		"--variations-override-country=us",
		"--disable-features=GlicCountryFiltering,GlicLocaleFiltering",
		"--disable-quic",
	}
	if !slices.Equal(std, wantStd) {
		t.Errorf("ChromeLaunchFlags(false) = %v, want %v", std, wantStd)
	}

	nuc := ChromeLaunchFlags(true)
	wantNuc := append(slices.Clone(wantStd), "--glic-automation")
	if !slices.Equal(nuc, wantNuc) {
		t.Errorf("ChromeLaunchFlags(true) = %v, want %v", nuc, wantNuc)
	}
}

func TestCheckWindowsRegion(t *testing.T) {
	nation, _, err := CheckWindowsRegion()
	if err != nil {
		t.Fatalf("CheckWindowsRegion failed: %v", err)
	}
	if nation == "" {
		t.Errorf("expected non-empty Windows Geo Nation code")
	}
}
