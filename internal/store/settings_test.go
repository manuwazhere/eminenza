package store

import (
	"context"
	"maps"
	"testing"
)

func TestSettings(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	if got, err := st.Settings(ctx); err != nil || len(got) != 0 {
		t.Fatalf("no settings = %v, %v", got, err)
	}
	for k, v := range map[string]string{"SEED_RATIO_MIN": "1.5", "TORRENT_UPLOAD_KIB": "100"} {
		if err := st.SetSetting(ctx, k, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetSetting(ctx, "SEED_RATIO_MIN", "2"); err != nil {
		t.Fatal(err)
	}
	got, err := st.Settings(ctx)
	if want := map[string]string{"SEED_RATIO_MIN": "2", "TORRENT_UPLOAD_KIB": "100"}; err != nil || !maps.Equal(got, want) {
		t.Errorf("settings = %v, %v; want %v", got, err, want)
	}
	if err := st.UnsetSetting(ctx, "TORRENT_UPLOAD_KIB"); err != nil {
		t.Fatal(err)
	}
	if err := st.UnsetSetting(ctx, "TORRENT_UPLOAD_KIB"); err != nil {
		t.Errorf("unsetting what is not there: %v", err)
	}
	if got, _ = st.Settings(ctx); !maps.Equal(got, map[string]string{"SEED_RATIO_MIN": "2"}) {
		t.Errorf("after the unset = %v", got)
	}
}
