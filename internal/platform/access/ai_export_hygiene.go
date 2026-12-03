package access

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

	"github.com/Karthikeyan49/Framwork/internal/ai"
)

func exportPathHasCredentials(r *http.Request) bool {
	if r.Pattern != dictionaryPattern && r.Pattern != bundleExportPattern && !recordExportPatterns[r.Pattern] {
		return false
	}
	return ai.ContainsCredentialShape(r.PathValue("app")) || ai.ContainsCredentialShape(r.PathValue("entity"))
}

func refuseSensitiveExport() reply {
	return denied(http.StatusUnprocessableEntity, "export_sensitive_content", "The export contains credential-shaped content")
}

// Check decoded strings so JSON escaping cannot hide credential shapes. Refuse
// the entire response to preserve dictionary, archive and pagination semantics.
func checkExportContent(value any) (reply, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return reply{}, err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	for {
		token, err := d.Token()
		if err == io.EOF {
			return reply{}, nil
		}
		if err != nil {
			return reply{}, err
		}
		if s, ok := token.(string); ok && ai.ContainsCredentialShape(s) {
			return refuseSensitiveExport(), nil
		}
	}
}
