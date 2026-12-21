package cloudboot

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/oauth2/google"
)

const gkeAPI = "https://container.googleapis.com/v1"

// GCP writes a kubeconfig for a GKE cluster when GKE_CLUSTER_NAME and GKE_CLUSTER_LOCATION are set
// (the project is GKE_PROJECT, else GOOGLE_CLOUD_PROJECT). The agent's service account needs
// roles/container.viewer. The image is distroless, so login is the built-in `gke-token` plugin, not gcloud.
func GCP(ctx context.Context) error {
	name, loc := os.Getenv("GKE_CLUSTER_NAME"), os.Getenv("GKE_CLUSTER_LOCATION")
	if name == "" || loc == "" {
		return nil
	}
	project := os.Getenv("GKE_PROJECT")
	if project == "" {
		project = os.Getenv("GOOGLE_CLOUD_PROJECT")
	}
	if project == "" {
		return fmt.Errorf("GKE_CLUSTER_NAME is set but no project: set GKE_PROJECT or GOOGLE_CLOUD_PROJECT")
	}
	client, err := google.DefaultClient(ctx, "https://www.googleapis.com/auth/cloud-platform")
	if err != nil {
		return fmt.Errorf("google credentials: %w", err)
	}
	endpoint, ca, err := gkeCluster(ctx, client, gkeAPI, project, loc, name)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	path := filepath.Join(os.TempDir(), "kubeconfig-gke")
	if err := os.WriteFile(path, []byte(kubeconfig(name, endpoint, ca, exe, []string{"gke-token"})), 0o600); err != nil {
		return err
	}
	os.Setenv("KUBECONFIG", path)
	return nil
}

// gkeCluster returns the API endpoint (as a URL) and the base64 CA certificate of a GKE cluster.
func gkeCluster(ctx context.Context, client *http.Client, base, project, loc, name string) (string, string, error) {
	url := fmt.Sprintf("%s/projects/%s/locations/%s/clusters/%s", base, project, loc, name)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("describe GKE cluster %s: %w", name, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("describe GKE cluster %s: %s: %.200s", name, resp.Status, body)
	}
	var c struct {
		Endpoint   string `json:"endpoint"`
		MasterAuth struct {
			CA string `json:"clusterCaCertificate"`
		} `json:"masterAuth"`
	}
	if err := json.Unmarshal(body, &c); err != nil || c.Endpoint == "" || c.MasterAuth.CA == "" {
		return "", "", fmt.Errorf("describe GKE cluster %s: no endpoint or CA in response", name)
	}
	return "https://" + c.Endpoint, c.MasterAuth.CA, nil
}

// RunGKEToken implements `agent gke-token`, the kubectl exec credential plugin: an access token from
// Application Default Credentials.
func RunGKEToken() error {
	ts, err := google.DefaultTokenSource(context.Background(), "https://www.googleapis.com/auth/cloud-platform")
	if err != nil {
		return err
	}
	tok, err := ts.Token()
	if err != nil {
		return err
	}
	exp := tok.Expiry
	if exp.IsZero() {
		exp = time.Now().Add(10 * time.Minute)
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{
		"apiVersion": "client.authentication.k8s.io/v1beta1",
		"kind":       "ExecCredential",
		"status":     map[string]string{"token": tok.AccessToken, "expirationTimestamp": exp.UTC().Format(time.RFC3339)},
	})
}
