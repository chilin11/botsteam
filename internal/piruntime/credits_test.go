package piruntime

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestCreditsAndDiagnosticSecrets(t *testing.T) {
	for _, token := range []string{"Bearer PRIVATE", "bEARer\tPRIVATE.ab=", "sk-proj-PRIVATE", "AIzaPRIVATE", "ghp_PRIVATE", "ya29.PRIVATE", `"access_token":"PRIVATE"`, "X-API-Key: PRIVATE", "apiKey: Bearer PRIVATE", "refresh_token=PRIVATE"} {
		raw := "403 " + strings.ToUpper(LowAICredits) + ". " + token
		msg, _ := json.Marshal(map[string]string{"role": "assistant", "stopReason": "error", "errorMessage": raw})
		_, _, err := assistantText(msg)
		var f *Failure
		if !errors.As(err, &f) || f.Code != "quota" || RetryCategory(raw) != "quota" || f.Error() != "Pi assistant stopped: error (provider quota or billing limit)" {
			t.Fatalf("missing fixed diagnosis: %v", err)
		}
		for _, text := range []string{RedactDiagnostic(raw), loginFailure([]string{raw}), signInFailure(raw, nil), (&Failure{text: raw}).Error()} {
			if strings.Contains(text, "PRIVATE") {
				t.Fatal("credential in diagnostic")
			}
		}
	}
	if RedactDiagnostic("task-level error") != "task-level error" {
		t.Fatal("damaged benign diagnosis")
	}
	for _, delay := range []string{"3minutes", "1second", "2h4", "1s.5"} {
		if ResetDelay("Resets in "+delay) != 0 {
			t.Errorf("accepted partial duration: %s", delay)
		}
	}
}
