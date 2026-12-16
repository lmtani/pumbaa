package pricing

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
)

// Credentials set up while pumbaa runs are found by the next call: a failure
// to find them used to be kept for the life of the process.
func TestGoogleClientIsLookedForAgainAfterAFailure(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "key.json")
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", keyFile) // not there yet
	g := newGoogleAPI()
	if _, err := g.httpClient(context.Background()); err == nil {
		t.Fatal("there are no credentials yet")
	}

	writeServiceAccountKey(t, keyFile) // the user logs in
	client, err := g.httpClient(context.Background())
	if err != nil || client == nil {
		t.Fatalf("the credentials are there now, yet: %v", err)
	}
	if again, _ := g.httpClient(context.Background()); again != client {
		t.Error("a client that was built should be kept")
	}
}

// writeServiceAccountKey writes a well-formed key of no real account: enough
// to build a client, which asks for no token until it is used.
func writeServiceAccountKey(t *testing.T, path string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	body, err := json.Marshal(map[string]string{
		"type":           "service_account",
		"project_id":     "test-project",
		"private_key_id": "test",
		"private_key":    string(pemKey),
		"client_email":   "test@test-project.iam.gserviceaccount.com",
		"client_id":      "1",
		"token_uri":      "https://oauth2.googleapis.com/token",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
}
