package agent

import (
	"strings"
	"testing"

	"goassistant/internal/tools"
)

func TestIsUnfinishedTransition(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    bool
	}{
		{
			name:    "screenshot promise to modify file",
			content: "Baik, saya akan memproses file `dashboard.html` tersebut untuk menghapus data bulan **Desember** (pada tabel, struktur data `dataSet`, maupun grafik bulanan), lalu mengirimkan kembali hasilnya sebagai file HTML baru ke sini.\n\nMohon tunggu sebentar, saya sedang memodifikasi kodenya.\n\n[OPSI: Batalkan proses | Lihat ringkasan perubahan]",
			want:    true,
		},
		{
			name:    "currently processing",
			content: "Saya sedang memproses data tersebut, mohon tunggu.",
			want:    true,
		},
		{
			name:    "completed summary",
			content: "Selesai, saya sudah mengirim file dashboard.html yang baru.",
			want:    false,
		},
		{
			name:    "normal answer",
			content: "Halo. Ada yang bisa saya bantu?",
			want:    false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isUnfinishedTransition(tt.content); got != tt.want {
				t.Fatalf("isUnfinishedTransition() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestBuildUnfinishedTransitionPromptListsOnlyExposedTools(t *testing.T) {
	exposed := []tools.Tool{
		pseudoStubTool{name: "discover_tools"},
		pseudoStubTool{name: "get_current_time"},
	}
	prompt := buildUnfinishedTransitionPrompt(exposed)
	for _, want := range []string{"discover_tools", "get_current_time", "HANYA dengan satu blok kode"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q: %s", want, prompt)
		}
	}
	if strings.Contains(prompt, "send_file") {
		t.Errorf("prompt should not leak hidden tool: %s", prompt)
	}
}
