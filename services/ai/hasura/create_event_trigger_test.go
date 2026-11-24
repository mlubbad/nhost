package hasura_test

import (
	"encoding/json"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/nhost/nhost/services/ai/hasura"
)

func TestOperationSpecColumns(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		columns any
		want    string
	}{
		{name: "all", columns: "*", want: `{"columns":"*","payload":"*"}`},
		{
			name:    "list",
			columns: []string{"model", "provider", "dimensions"},
			want:    `{"columns":["model","provider","dimensions"],"payload":"*"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			encoded, err := json.Marshal(hasura.OperationSpec{Columns: tt.columns, Payload: "*"})
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}

			if diff := cmp.Diff(tt.want, string(encoded)); diff != "" {
				t.Errorf("JSON (-want +got): %s", diff)
			}
		})
	}
}
