// Package cloudboot prepares the process for the cloud it runs on: kubeconfig for EKS or GKE and the
// kubectl exec-credential plugins that replace aws/gcloud in the distroless image.
package cloudboot

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// The container is distroless: no shell and no aws CLI. This file does what an entrypoint script
// and `aws eks get-token` would do, using the task, pod or runtime role from the environment.
//
//	GEMINI_SECRET_ID   Secrets Manager secret holding the Gemini API key (used when GEMINI_API_KEY is unset)
//	EKS_CLUSTER_NAME   cluster to write a kubeconfig for (not needed inside the cluster itself)

// AWS loads the Gemini key and writes a kubeconfig when the matching variables are set.
func AWS(ctx context.Context) error {
	secretID, cluster := os.Getenv("GEMINI_SECRET_ID"), os.Getenv("EKS_CLUSTER_NAME")
	if (secretID == "" || os.Getenv("GEMINI_API_KEY") != "") && cluster == "" {
		return nil
	}
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return fmt.Errorf("load AWS config: %w", err)
	}
	if secretID != "" && os.Getenv("GEMINI_API_KEY") == "" {
		out, err := secretsmanager.NewFromConfig(cfg).GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: &secretID})
		if err != nil || out.SecretString == nil {
			return fmt.Errorf("read secret %s: %v", secretID, err)
		}
		os.Setenv("GEMINI_API_KEY", *out.SecretString)
		os.Setenv("GOOGLE_API_KEY", *out.SecretString)
	}
	if cluster != "" {
		d, err := eks.NewFromConfig(cfg).DescribeCluster(ctx, &eks.DescribeClusterInput{Name: &cluster})
		if err != nil || d.Cluster == nil || d.Cluster.Endpoint == nil || d.Cluster.CertificateAuthority == nil || d.Cluster.CertificateAuthority.Data == nil {
			return fmt.Errorf("describe EKS cluster %s: %v", cluster, err)
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		path := filepath.Join(os.TempDir(), "kubeconfig")
		kc := kubeconfig(cluster, *d.Cluster.Endpoint, *d.Cluster.CertificateAuthority.Data, exe, []string{"eks-token", "--cluster", cluster, "--region", cfg.Region})
		if err := os.WriteFile(path, []byte(kc), 0o600); err != nil {
			return err
		}
		os.Setenv("KUBECONFIG", path)
	}
	return nil
}

// kubeconfig returns a kubeconfig that gets its token from `<exe> <args...>` (eks-token or gke-token). caB64 is already base64.
func kubeconfig(cluster, endpoint, caB64, exe string, args []string) string {
	q := func(s string) string { b, _ := json.Marshal(s); return string(b) } // JSON strings are valid YAML
	qs := func(v []string) string { b, _ := json.Marshal(v); return string(b) }
	return fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: %[1]s
  cluster:
    server: %[2]s
    certificate-authority-data: %[3]s
users:
- name: agent
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1beta1
      command: %[4]s
      args: %[5]s
contexts:
- name: agent
  context: {cluster: %[1]s, user: agent}
current-context: agent
`, q(cluster), q(endpoint), q(caB64), q(exe), qs(args))
}

// eksToken builds the bearer token EKS accepts: a presigned STS GetCallerIdentity URL bound to the cluster name.
func eksToken(ctx context.Context, cfg aws.Config, cluster string) (string, time.Time, error) {
	req, err := sts.NewPresignClient(sts.NewFromConfig(cfg)).PresignGetCallerIdentity(ctx, &sts.GetCallerIdentityInput{},
		func(po *sts.PresignOptions) {
			po.ClientOptions = append(po.ClientOptions, func(o *sts.Options) {
				o.APIOptions = append(o.APIOptions, smithyhttp.AddHeaderValue("x-k8s-aws-id", cluster))
			})
		})
	if err != nil {
		return "", time.Time{}, err
	}
	return "k8s-aws-v1." + base64.RawURLEncoding.EncodeToString([]byte(req.URL)), time.Now().Add(14 * time.Minute), nil
}

// RunEKSToken implements `agent eks-token --cluster X --region Y`, the kubectl exec credential plugin.
func RunEKSToken(args []string) error {
	var cluster, region string
	for i := 0; i+1 < len(args); i += 2 {
		switch args[i] {
		case "--cluster":
			cluster = args[i+1]
		case "--region":
			region = args[i+1]
		}
	}
	if cluster == "" {
		return fmt.Errorf("usage: eks-token --cluster NAME [--region REGION]")
	}
	opts := []func(*config.LoadOptions) error{}
	if region != "" {
		opts = append(opts, config.WithRegion(region))
	}
	cfg, err := config.LoadDefaultConfig(context.Background(), opts...)
	if err != nil {
		return err
	}
	token, exp, err := eksToken(context.Background(), cfg, cluster)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{
		"apiVersion": "client.authentication.k8s.io/v1beta1",
		"kind":       "ExecCredential",
		"status":     map[string]string{"token": token, "expirationTimestamp": exp.UTC().Format(time.RFC3339)},
	})
}
