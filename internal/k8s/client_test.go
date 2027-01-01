package k8s

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/yaml"

	"github.com/nilpntr/svtui/internal/sveltos"
)

const (
	defaultEnvtestBinDir    = "/Users/sammobach/Library/Application Support/io.kubebuilder.envtest/k8s/1.37.0-darwin-arm64"
	defaultAddonCRDsDir     = "/Users/sammobach/CodingProjects/addon-controller/config/crd/bases"
	defaultLibSveltosCRDDir = "/Users/sammobach/CodingProjects/libsveltos/config/crd/bases"
)

var gvrCRDs = schema.GroupVersionResource{
	Group:    "apiextensions.k8s.io",
	Version:  "v1",
	Resource: "customresourcedefinitions",
}

type testAPIServer struct {
	restCfg    *rest.Config
	dyn        dynamic.Interface
	caCertPath string
	clientCert string
	clientKey  string
	serverURL  string
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate ephemeral port: %v", err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func writePEM(t *testing.T, path, pemType string, der []byte) {
	t.Helper()
	var buf bytes.Buffer
	if err := pem.Encode(&buf, &pem.Block{Type: pemType, Bytes: der}); err != nil {
		t.Fatalf("encode PEM %s: %v", path, err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write PEM %s: %v", path, err)
	}
}

func generateTestPKI(t *testing.T, dir string) (caCertPath, serverCertPath, serverKeyPath, clientCertPath, clientKeyPath, saPubPath, saKeyPath string) {
	t.Helper()

	now := time.Now().Add(-time.Hour)
	expiry := now.Add(24 * time.Hour)

	// CA key & cert
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "svtui-test-ca"},
		NotBefore:             now,
		NotAfter:              expiry,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create CA cert: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse CA cert: %v", err)
	}
	caCertPath = filepath.Join(dir, "ca.crt")
	writePEM(t, caCertPath, "CERTIFICATE", caDER)

	// kube-apiserver TLS cert
	srvKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate server key: %v", err)
	}
	srvTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "kube-apiserver"},
		NotBefore:    now,
		NotAfter:     expiry,
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTmpl, caCert, &srvKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create server cert: %v", err)
	}
	srvKeyDER, err := x509.MarshalECPrivateKey(srvKey)
	if err != nil {
		t.Fatalf("marshal server key: %v", err)
	}
	serverCertPath = filepath.Join(dir, "apiserver.crt")
	serverKeyPath = filepath.Join(dir, "apiserver.key")
	writePEM(t, serverCertPath, "CERTIFICATE", srvDER)
	writePEM(t, serverKeyPath, "EC PRIVATE KEY", srvKeyDER)

	// Admin client cert (O=system:masters grants cluster-admin without RBAC setup)
	cliKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate client key: %v", err)
	}
	cliTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(3),
		Subject: pkix.Name{
			CommonName:   "svtui-admin",
			Organization: []string{"system:masters"},
		},
		NotBefore:   now,
		NotAfter:    expiry,
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	cliDER, err := x509.CreateCertificate(rand.Reader, cliTmpl, caCert, &cliKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create client cert: %v", err)
	}
	cliKeyDER, err := x509.MarshalECPrivateKey(cliKey)
	if err != nil {
		t.Fatalf("marshal client key: %v", err)
	}
	clientCertPath = filepath.Join(dir, "admin.crt")
	clientKeyPath = filepath.Join(dir, "admin.key")
	writePEM(t, clientCertPath, "CERTIFICATE", cliDER)
	writePEM(t, clientKeyPath, "EC PRIVATE KEY", cliKeyDER)

	// Service account RSA signing key pair
	saKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate SA key: %v", err)
	}
	saPubDER, err := x509.MarshalPKIXPublicKey(&saKey.PublicKey)
	if err != nil {
		t.Fatalf("marshal SA pub key: %v", err)
	}
	saKeyPath = filepath.Join(dir, "sa.key")
	saPubPath = filepath.Join(dir, "sa.pub")
	writePEM(t, saKeyPath, "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(saKey))
	writePEM(t, saPubPath, "PUBLIC KEY", saPubDER)

	return caCertPath, serverCertPath, serverKeyPath, clientCertPath, clientKeyPath, saPubPath, saKeyPath
}

func startRealAPIServer(t *testing.T) (*testAPIServer, string, string) {
	t.Helper()

	binDir := envOrDefault("KUBEBUILDER_ASSETS", defaultEnvtestBinDir)
	addonCRDs := envOrDefault("SVELTOS_ADDON_CRDS", defaultAddonCRDsDir)
	libCRDs := envOrDefault("SVELTOS_LIB_CRDS", defaultLibSveltosCRDDir)

	etcdBin := filepath.Join(binDir, "etcd")
	apiserverBin := filepath.Join(binDir, "kube-apiserver")
	for _, p := range []string{etcdBin, apiserverBin, addonCRDs, libCRDs} {
		if _, err := os.Stat(p); err != nil {
			t.Skipf("skipping real kube-apiserver integration tests; required path missing (%s): %v", p, err)
		}
	}

	// Register TempDir before process cleanups so t.Cleanup (LIFO) kills processes before removing files.
	tmpDir := t.TempDir()
	etcdDataDir := filepath.Join(tmpDir, "etcd")
	certsDir := filepath.Join(tmpDir, "certs")
	if err := os.MkdirAll(certsDir, 0o700); err != nil {
		t.Fatalf("mkdir certs: %v", err)
	}

	caCert, srvCert, srvKey, cliCert, cliKey, saPub, saKey := generateTestPKI(t, certsDir)

	etcdClientPort := freePort(t)
	etcdPeerPort := freePort(t)
	apiPort := freePort(t)

	etcdClientURL := fmt.Sprintf("http://127.0.0.1:%d", etcdClientPort)
	etcdPeerURL := fmt.Sprintf("http://127.0.0.1:%d", etcdPeerPort)

	var etcdLog bytes.Buffer
	etcdCmd := exec.Command(etcdBin,
		"--name=default",
		"--data-dir="+etcdDataDir,
		"--listen-client-urls="+etcdClientURL,
		"--advertise-client-urls="+etcdClientURL,
		"--listen-peer-urls="+etcdPeerURL,
		"--initial-advertise-peer-urls="+etcdPeerURL,
		"--initial-cluster=default="+etcdPeerURL,
		"--unsafe-no-fsync=true",
		"--log-level=error",
	)
	etcdCmd.Stdout = &etcdLog
	etcdCmd.Stderr = &etcdLog
	if err := etcdCmd.Start(); err != nil {
		t.Fatalf("start etcd: %v", err)
	}
	t.Cleanup(func() {
		if etcdCmd.Process != nil {
			_ = etcdCmd.Process.Kill()
			_ = etcdCmd.Wait()
		}
	})

	// Wait for etcd to accept HTTP health checks.
	etcdHTTP := &http.Client{Timeout: 500 * time.Millisecond}
	etcdReady := false
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
		resp, err := etcdHTTP.Get(etcdClientURL + "/health")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				etcdReady = true
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !etcdReady {
		t.Fatalf("etcd did not become ready in time:\n%s", etcdLog.String())
	}

	var apiLog bytes.Buffer
	apiCmd := exec.Command(apiserverBin,
		"--etcd-servers="+etcdClientURL,
		"--bind-address=127.0.0.1",
		fmt.Sprintf("--secure-port=%d", apiPort),
		"--tls-cert-file="+srvCert,
		"--tls-private-key-file="+srvKey,
		"--client-ca-file="+caCert,
		"--service-account-issuer=https://kubernetes.default.svc",
		"--service-account-key-file="+saPub,
		"--service-account-signing-key-file="+saKey,
		"--authorization-mode=Node,RBAC",
		"--service-cluster-ip-range=10.0.0.0/24",
		"--allow-privileged=true",
		"--cert-dir="+certsDir,
	)
	apiCmd.Stdout = &apiLog
	apiCmd.Stderr = &apiLog
	if err := apiCmd.Start(); err != nil {
		t.Fatalf("start kube-apiserver: %v", err)
	}
	t.Cleanup(func() {
		if apiCmd.Process != nil {
			_ = apiCmd.Process.Kill()
			_ = apiCmd.Wait()
		}
	})

	caPEM, err := os.ReadFile(caCert)
	if err != nil {
		t.Fatalf("read CA cert: %v", err)
	}
	caPool := x509.NewCertPool()
	if !caPool.AppendCertsFromPEM(caPEM) {
		t.Fatalf("parse CA cert into pool")
	}
	pair, err := tls.LoadX509KeyPair(cliCert, cliKey)
	if err != nil {
		t.Fatalf("load client keypair: %v", err)
	}
	apiHTTP := &http.Client{
		Timeout: 1 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				RootCAs:      caPool,
				Certificates: []tls.Certificate{pair},
			},
		},
	}

	serverURL := fmt.Sprintf("https://127.0.0.1:%d", apiPort)
	apiReady := false
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); {
		resp, err := apiHTTP.Get(serverURL + "/readyz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				apiReady = true
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !apiReady {
		t.Fatalf("kube-apiserver did not become ready in time:\n%s", apiLog.String())
	}

	restCfg := &rest.Config{
		Host: serverURL,
		TLSClientConfig: rest.TLSClientConfig{
			CAFile:   caCert,
			CertFile: cliCert,
			KeyFile:  cliKey,
		},
		QPS:   50,
		Burst: 100,
	}
	dyn, err := dynamic.NewForConfig(restCfg)
	if err != nil {
		t.Fatalf("create dynamic client: %v", err)
	}

	return &testAPIServer{
		restCfg:    restCfg,
		dyn:        dyn,
		caCertPath: caCert,
		clientCert: cliCert,
		clientKey:  cliKey,
		serverURL:  serverURL,
	}, addonCRDs, libCRDs
}

func installSveltosCRDs(t *testing.T, ctx context.Context, dyn dynamic.Interface, addonDir, libDir string) {
	t.Helper()

	crdFiles := []string{
		filepath.Join(addonDir, "config.projectsveltos.io_clusterprofiles.yaml"),
		filepath.Join(addonDir, "config.projectsveltos.io_profiles.yaml"),
		filepath.Join(addonDir, "config.projectsveltos.io_clustersummaries.yaml"),
		filepath.Join(addonDir, "config.projectsveltos.io_clusterconfigurations.yaml"),
		filepath.Join(addonDir, "config.projectsveltos.io_clusterreports.yaml"),
		filepath.Join(addonDir, "config.projectsveltos.io_clusterpromotions.yaml"),
		filepath.Join(libDir, "lib.projectsveltos.io_sveltosclusters.yaml"),
		filepath.Join(libDir, "lib.projectsveltos.io_classifiers.yaml"),
		filepath.Join(libDir, "lib.projectsveltos.io_eventsources.yaml"),
		filepath.Join(libDir, "lib.projectsveltos.io_clusterhealthchecks.yaml"),
	}

	var crdNames []string
	for _, f := range crdFiles {
		rawYAML, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read CRD %s: %v", f, err)
		}
		jsonBytes, err := yaml.YAMLToJSON(rawYAML)
		if err != nil {
			t.Fatalf("convert CRD YAML to JSON %s: %v", f, err)
		}
		var obj unstructured.Unstructured
		if err := obj.UnmarshalJSON(jsonBytes); err != nil {
			t.Fatalf("unmarshal CRD %s: %v", f, err)
		}
		created, err := dyn.Resource(gvrCRDs).Create(ctx, &obj, metav1.CreateOptions{})
		if err != nil {
			t.Fatalf("create CRD %s: %v", obj.GetName(), err)
		}
		crdNames = append(crdNames, created.GetName())
	}

	// Wait for every CRD to report Established=True.
	deadline := time.Now().Add(20 * time.Second)
	for _, name := range crdNames {
		established := false
		for time.Now().Before(deadline) {
			crd, err := dyn.Resource(gvrCRDs).Get(ctx, name, metav1.GetOptions{})
			if err == nil && isCRDEstablished(crd) {
				established = true
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if !established {
			t.Fatalf("CRD %s did not reach Established=True in time", name)
		}
	}

	// Verify API discovery serves every installed Sveltos GVR.
	checkGVRs := []schema.GroupVersionResource{
		gvrClusterProfiles,
		gvrProfiles,
		gvrClusterSummaries,
		gvrClusterConfigs,
		gvrClusterReports,
		gvrClusterPromotions,
		gvrSveltosClusters,
		gvrClassifiers,
		gvrEventSources,
		gvrClusterHealthCheck,
	}
	for _, gvr := range checkGVRs {
		ready := false
		for time.Now().Before(deadline) {
			if _, err := dyn.Resource(gvr).List(ctx, metav1.ListOptions{}); err == nil {
				ready = true
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if !ready {
			t.Fatalf("GVR %v not listable after CRD installation", gvr)
		}
	}
}

func isCRDEstablished(crd *unstructured.Unstructured) bool {
	conds, found, err := unstructured.NestedSlice(crd.Object, "status", "conditions")
	if err != nil || !found {
		return false
	}
	for _, item := range conds {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if m["type"] == "Established" && m["status"] == "True" {
			return true
		}
	}
	return false
}

func createWithStatus(t *testing.T, ctx context.Context, ri dynamic.ResourceInterface, obj *unstructured.Unstructured, status map[string]any) *unstructured.Unstructured {
	t.Helper()
	created, err := ri.Create(ctx, obj, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("create %s %s/%s: %v", obj.GetKind(), obj.GetNamespace(), obj.GetName(), err)
	}
	if status == nil {
		return created
	}
	created.Object["status"] = status
	updated, err := ri.UpdateStatus(ctx, created, metav1.UpdateOptions{})
	if err != nil {
		t.Fatalf("update status %s %s/%s: %v", obj.GetKind(), obj.GetNamespace(), obj.GetName(), err)
	}
	return updated
}

func seedRealisticSveltosResources(t *testing.T, ctx context.Context, dyn dynamic.Interface) {
	t.Helper()

	// 1. Namespaces: prod and staging
	for _, ns := range []string{"prod", "staging"} {
		_, err := dyn.Resource(gvrNamespaces).Create(ctx, &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "v1",
				"kind":       "Namespace",
				"metadata": map[string]any{
					"name": ns,
				},
			},
		}, metav1.CreateOptions{})
		if err != nil {
			t.Fatalf("create namespace %s: %v", ns, err)
		}
	}

	// 2. SveltosClusters: prod/eu-west-1 (healthy) and staging/stg-1 (paused)
	createWithStatus(t, ctx, dyn.Resource(gvrSveltosClusters).Namespace("prod"),
		&unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "lib.projectsveltos.io/v1beta1",
				"kind":       "SveltosCluster",
				"metadata": map[string]any{
					"name":      "eu-west-1",
					"namespace": "prod",
					"labels":    map[string]any{"env": "prod"},
				},
				"spec": map[string]any{
					"paused": false,
				},
			},
		},
		map[string]any{
			"ready":            true,
			"connectionStatus": "Healthy",
			"version":          "v1.31.2",
		},
	)

	createWithStatus(t, ctx, dyn.Resource(gvrSveltosClusters).Namespace("staging"),
		&unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "lib.projectsveltos.io/v1beta1",
				"kind":       "SveltosCluster",
				"metadata": map[string]any{
					"name":      "stg-1",
					"namespace": "staging",
					"labels":    map[string]any{"env": "staging"},
				},
				"spec": map[string]any{
					"paused": true,
				},
			},
		},
		map[string]any{
			"ready":            true,
			"connectionStatus": "Healthy",
			"version":          "v1.31.0",
		},
	)

	// 3. ClusterProfiles: cp-base (with policyRefs) and cp-apps (with dependsOn, helmCharts, policyRefs, status.failedClusters)
	createWithStatus(t, ctx, dyn.Resource(gvrClusterProfiles),
		&unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "config.projectsveltos.io/v1beta1",
				"kind":       "ClusterProfile",
				"metadata": map[string]any{
					"name": "cp-base",
				},
				"spec": map[string]any{
					"syncMode": "Continuous",
					"tier":     int64(50),
					"clusterSelector": map[string]any{
						"matchLabels": map[string]any{"env": "prod"},
					},
					"policyRefs": []any{
						map[string]any{
							"kind":      "ConfigMap",
							"name":      "base-netpol",
							"namespace": "prod",
						},
					},
				},
			},
		},
		map[string]any{
			"matchingClusters": []any{
				map[string]any{
					"apiVersion": "lib.projectsveltos.io/v1beta1",
					"kind":       "SveltosCluster",
					"namespace":  "prod",
					"name":       "eu-west-1",
				},
			},
		},
	)

	cpApps := createWithStatus(t, ctx, dyn.Resource(gvrClusterProfiles),
		&unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "config.projectsveltos.io/v1beta1",
				"kind":       "ClusterProfile",
				"metadata": map[string]any{
					"name": "cp-apps",
				},
				"spec": map[string]any{
					"syncMode":  "ContinuousWithDriftDetection",
					"tier":      int64(100),
					"dependsOn": []any{"cp-base"},
					"clusterSelector": map[string]any{
						"matchLabels": map[string]any{"env": "prod"},
					},
					"helmCharts": []any{
						map[string]any{
							"repositoryURL":    "https://kubernetes.github.io/ingress-nginx",
							"repositoryName":   "ingress-nginx",
							"chartName":        "ingress-nginx/ingress-nginx",
							"chartVersion":     "4.11.0",
							"releaseName":      "ingress-nginx",
							"releaseNamespace": "ingress",
						},
					},
					"policyRefs": []any{
						map[string]any{
							"kind":      "ConfigMap",
							"name":      "app-quotas",
							"namespace": "prod",
						},
					},
				},
			},
		},
		map[string]any{
			"matchingClusters": []any{
				map[string]any{
					"apiVersion": "lib.projectsveltos.io/v1beta1",
					"kind":       "SveltosCluster",
					"namespace":  "prod",
					"name":       "eu-west-1",
				},
			},
			"failedClusters": []any{
				map[string]any{
					"clusterRef": map[string]any{
						"apiVersion": "lib.projectsveltos.io/v1beta1",
						"kind":       "SveltosCluster",
						"namespace":  "prod",
						"name":       "eu-west-1",
					},
					"failureMessage":  "failed to sync helm chart ingress-nginx",
					"lastFailureTime": time.Now().UTC().Format(time.RFC3339),
				},
			},
		},
	)

	// 4. Profiles in prod and staging
	_, err := dyn.Resource(gvrProfiles).Namespace("prod").Create(ctx, &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "config.projectsveltos.io/v1beta1",
			"kind":       "Profile",
			"metadata": map[string]any{
				"name":      "payments-profile",
				"namespace": "prod",
			},
			"spec": map[string]any{
				"syncMode": "Continuous",
				"clusterSelector": map[string]any{
					"matchLabels": map[string]any{"env": "prod"},
				},
				"policyRefs": []any{
					map[string]any{
						"kind": "ConfigMap",
						"name": "payments-cm",
					},
				},
			},
		},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("create prod profile: %v", err)
	}

	stgProfile, err := dyn.Resource(gvrProfiles).Namespace("staging").Create(ctx, &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "config.projectsveltos.io/v1beta1",
			"kind":       "Profile",
			"metadata": map[string]any{
				"name":      "staging-app-profile",
				"namespace": "staging",
			},
			"spec": map[string]any{
				"syncMode": "Continuous",
				"clusterSelector": map[string]any{
					"matchLabels": map[string]any{"env": "staging"},
				},
			},
		},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("create staging profile: %v", err)
	}

	// 5. ClusterSummaries:
	// - prod/cp-apps-sveltos-eu-west-1: Resources Provisioned, Helm Failed (with failureMessage & consecutiveFailures=3), HelmRelease Conflict
	createWithStatus(t, ctx, dyn.Resource(gvrClusterSummaries).Namespace("prod"),
		&unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "config.projectsveltos.io/v1beta1",
				"kind":       "ClusterSummary",
				"metadata": map[string]any{
					"name":      "cp-apps-sveltos-eu-west-1",
					"namespace": "prod",
					"ownerReferences": []any{
						map[string]any{
							"apiVersion": "config.projectsveltos.io/v1beta1",
							"kind":       "ClusterProfile",
							"name":       cpApps.GetName(),
							"uid":        string(cpApps.GetUID()),
						},
					},
				},
				"spec": map[string]any{
					"clusterNamespace": "prod",
					"clusterName":      "eu-west-1",
					"clusterType":      "Sveltos",
					"clusterProfileSpec": map[string]any{
						"syncMode":  "ContinuousWithDriftDetection",
						"dependsOn": []any{"cp-base"},
					},
				},
			},
		},
		map[string]any{
			"dependencies": "all dependencies deployed",
			"featureSummaries": []any{
				map[string]any{
					"featureID":       "Resources",
					"status":          "Provisioned",
					"lastAppliedTime": time.Now().UTC().Format(time.RFC3339),
				},
				map[string]any{
					"featureID":           "Helm",
					"status":              "Failed",
					"failureMessage":      "helm install timed out waiting for ingress-nginx",
					"consecutiveFailures": int64(3),
				},
			},
			"helmReleaseSummaries": []any{
				map[string]any{
					"releaseName":      "ingress-nginx",
					"releaseNamespace": "ingress",
					"status":           "Conflict",
					"conflictMessage":  "release ingress/ingress-nginx is managed by ClusterProfile cp-legacy",
					"chartName":        "ingress-nginx/ingress-nginx",
					"chartVersion":     "4.11.0",
				},
			},
		},
	)

	// - staging/staging-app-profile-sveltos-stg-1: Provisioned
	createWithStatus(t, ctx, dyn.Resource(gvrClusterSummaries).Namespace("staging"),
		&unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "config.projectsveltos.io/v1beta1",
				"kind":       "ClusterSummary",
				"metadata": map[string]any{
					"name":      "staging-app-profile-sveltos-stg-1",
					"namespace": "staging",
					"ownerReferences": []any{
						map[string]any{
							"apiVersion": "config.projectsveltos.io/v1beta1",
							"kind":       "Profile",
							"name":       stgProfile.GetName(),
							"uid":        string(stgProfile.GetUID()),
						},
					},
				},
				"spec": map[string]any{
					"clusterNamespace": "staging",
					"clusterName":      "stg-1",
					"clusterType":      "Sveltos",
				},
			},
		},
		map[string]any{
			"featureSummaries": []any{
				map[string]any{
					"featureID": "Resources",
					"status":    "Provisioned",
				},
			},
		},
	)

	// 6. ClusterPromotion with a manual approval stage
	createWithStatus(t, ctx, dyn.Resource(gvrClusterPromotions),
		&unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "config.projectsveltos.io/v1beta1",
				"kind":       "ClusterPromotion",
				"metadata": map[string]any{
					"name": "progressive-rollout",
				},
				"spec": map[string]any{
					"profileSpec": map[string]any{
						"syncMode": "Continuous",
						"helmCharts": []any{
							map[string]any{
								"repositoryURL":    "https://charts.jetstack.io",
								"repositoryName":   "jetstack",
								"chartName":        "jetstack/cert-manager",
								"chartVersion":     "v1.16.1",
								"releaseName":      "cert-manager",
								"releaseNamespace": "cert-manager",
							},
						},
					},
					"stages": []any{
						map[string]any{
							"name": "staging",
							"clusterSelector": map[string]any{
								"matchLabels": map[string]any{"env": "staging"},
							},
							"trigger": map[string]any{
								"auto": map[string]any{
									"delay": "5m",
								},
							},
						},
						map[string]any{
							"name": "production",
							"clusterSelector": map[string]any{
								"matchLabels": map[string]any{"env": "prod"},
							},
							"trigger": map[string]any{
								"manual": map[string]any{
									"approved": false,
								},
							},
						},
					},
				},
			},
		},
		map[string]any{
			"currentStageName": "production",
			"stages": []any{
				map[string]any{
					"name":                     "staging",
					"currentStatusDescription": "Completed",
					"clusterCounts": map[string]any{
						"matching":     int64(1),
						"provisioned":  int64(1),
						"provisioning": int64(0),
						"pending":      int64(0),
						"failed":       int64(0),
					},
				},
				map[string]any{
					"name":                     "production",
					"currentStatusDescription": "Waiting for manual approval",
					"clusterCounts": map[string]any{
						"matching":     int64(1),
						"provisioned":  int64(1),
						"provisioning": int64(0),
						"pending":      int64(0),
						"failed":       int64(0),
					},
				},
			},
		},
	)
}

func waitForSnapshot(t *testing.T, ch <-chan WatchUpdate, timeout time.Duration, desc string, pred func(sveltos.Snapshot) bool) sveltos.Snapshot {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var last sveltos.Snapshot
	for {
		select {
		case upd, ok := <-ch:
			if !ok {
				t.Fatalf("watch channel closed unexpectedly while waiting for %s (last=%+v)", desc, last)
			}
			if upd.Err != nil {
				t.Fatalf("watch update error while waiting for %s: %v", desc, upd.Err)
			}
			last = upd.Snapshot
			if pred(last) {
				return last
			}
		case <-timer.C:
			t.Fatalf("timed out after %v waiting for %s (last snapshot: profiles=%d summaries=%d events=%d state=%s)",
				timeout, desc, len(last.Profiles), len(last.Summaries), last.WatchEvents, last.WatchState)
		}
	}
}

func TestKubeClientRealAPIServerIntegration(t *testing.T) {
	srv, addonCRDs, libCRDs := startRealAPIServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	// 1. Install real Sveltos CRDs and wait for Established.
	installSveltosCRDs(t, ctx, srv.dyn, addonCRDs, libCRDs)

	// 2. Seed realistic multi-namespace Sveltos resources.
	seedRealisticSveltosResources(t, ctx, srv.dyn)

	client, err := NewFromConfig(srv.restCfg, "envtest-ctx", false)
	if err != nil {
		t.Fatalf("NewFromConfig: %v", err)
	}

	// 3. Test Pull mode (Fetch): All namespaces + Namespace-scoped ("prod").
	t.Run("PullMode_Fetch", func(t *testing.T) {
		snap, err := client.Fetch(ctx, "")
		if err != nil {
			t.Fatalf("Fetch(all): %v", err)
		}
		if snap.Mode != sveltos.ModePull {
			t.Fatalf("expected ModePull, got %q", snap.Mode)
		}
		if snap.WatchState != "pull" {
			t.Fatalf("expected WatchState=pull, got %q", snap.WatchState)
		}
		if snap.Context != "envtest-ctx" {
			t.Fatalf("expected Context=envtest-ctx, got %q", snap.Context)
		}

		// Verify none of the installed Sveltos CRDs are reported missing.
		installedLabels := []string{
			"ClusterProfile", "Profile", "ClusterSummary", "ClusterConfiguration",
			"ClusterReport", "ClusterPromotion", "SveltosCluster", "Classifier",
			"EventSource", "ClusterHealthCheck",
		}
		for _, lbl := range installedLabels {
			if slices.Contains(snap.MissingCRDs, lbl) {
				t.Errorf("installed CRD %q was reported in MissingCRDs: %v", lbl, snap.MissingCRDs)
			}
		}

		// Verify all profiles: 2 ClusterProfiles + 2 Profiles = 4.
		if len(snap.Profiles) != 4 {
			t.Fatalf("expected 4 profiles, got %d: %+v", len(snap.Profiles), snap.Profiles)
		}
		byProfileKey := map[string]sveltos.Profile{}
		for _, p := range snap.Profiles {
			byProfileKey[p.Key()] = p
		}
		cpApps, ok := byProfileKey["ClusterProfile/cp-apps"]
		if !ok {
			t.Fatalf("missing ClusterProfile/cp-apps in snapshot")
		}
		if !slices.Equal(cpApps.DependsOn, []string{"cp-base"}) {
			t.Errorf("cp-apps DependsOn = %v, want [cp-base]", cpApps.DependsOn)
		}
		if len(cpApps.HelmCharts) != 1 || cpApps.HelmCharts[0].ReleaseName != "ingress-nginx" {
			t.Errorf("cp-apps HelmCharts = %+v, want ingress-nginx", cpApps.HelmCharts)
		}
		if len(cpApps.PolicyRefs) != 1 || cpApps.PolicyRefs[0].Name != "app-quotas" {
			t.Errorf("cp-apps PolicyRefs = %+v, want app-quotas", cpApps.PolicyRefs)
		}
		if len(cpApps.FailedClusters) != 1 || !strings.Contains(cpApps.FailedClusters[0].FailureMessage, "ingress-nginx") {
			t.Errorf("cp-apps FailedClusters = %+v, want 1 failure", cpApps.FailedClusters)
		}

		// Verify SveltosClusters & ClusterHealth diagnostics.
		if len(snap.Clusters) != 2 {
			t.Fatalf("expected 2 SveltosClusters, got %d", len(snap.Clusters))
		}
		byCluster := map[string]sveltos.ManagedCluster{}
		for _, cl := range snap.Clusters {
			byCluster[cl.Short()] = cl
		}
		prodCluster, ok := byCluster["prod/eu-west-1"]
		if !ok {
			t.Fatalf("missing SveltosCluster prod/eu-west-1")
		}
		if lvl, _ := sveltos.ClusterHealth(prodCluster); lvl != sveltos.HealthHealthy {
			t.Errorf("prod/eu-west-1 health = %v, want Healthy", lvl)
		}
		stgCluster, ok := byCluster["staging/stg-1"]
		if !ok {
			t.Fatalf("missing SveltosCluster staging/stg-1")
		}
		if !stgCluster.Paused {
			t.Errorf("staging/stg-1 expected Paused=true")
		}
		if lvl, _ := sveltos.ClusterHealth(stgCluster); lvl != sveltos.HealthPaused {
			t.Errorf("staging/stg-1 health = %v, want Paused", lvl)
		}

		// Verify ClusterSummaries & SummaryHealth diagnostics.
		if len(snap.Summaries) != 2 {
			t.Fatalf("expected 2 ClusterSummaries, got %d", len(snap.Summaries))
		}
		var prodCS sveltos.ClusterSummary
		foundProdCS := false
		for _, cs := range snap.Summaries {
			if cs.Namespace == "prod" && cs.Name == "cp-apps-sveltos-eu-west-1" {
				prodCS = cs
				foundProdCS = true
			}
		}
		if !foundProdCS {
			t.Fatalf("missing prod/cp-apps-sveltos-eu-west-1 ClusterSummary")
		}
		if len(prodCS.FeatureSummaries) != 2 {
			t.Fatalf("expected 2 featureSummaries, got %d", len(prodCS.FeatureSummaries))
		}
		var gotProvisioned, gotFailed bool
		for _, fs := range prodCS.FeatureSummaries {
			if fs.FeatureID == "Resources" && fs.Status == sveltos.StatusProvisioned {
				gotProvisioned = true
			}
			if fs.FeatureID == "Helm" && fs.Status == sveltos.StatusFailed &&
				fs.ConsecutiveFailures == 3 && strings.Contains(fs.FailureMessage, "timed out") {
				gotFailed = true
			}
		}
		if !gotProvisioned || !gotFailed {
			t.Errorf("unexpected featureSummaries: %+v", prodCS.FeatureSummaries)
		}
		if len(prodCS.HelmReleaseSummaries) != 1 || prodCS.HelmReleaseSummaries[0].Status != "Conflict" {
			t.Errorf("expected 1 Conflict helmReleaseSummary, got %+v", prodCS.HelmReleaseSummaries)
		}
		csHealth, csDiags := sveltos.SummaryHealth(prodCS)
		if csHealth != sveltos.HealthFailed {
			t.Errorf("prodCS health = %v, want Failed", csHealth)
		}
		if len(csDiags) < 2 {
			t.Errorf("expected at least 2 diagnostics (Helm failure + Conflict), got %+v", csDiags)
		}
		rollup := sveltos.RollupProfile(cpApps, snap.Summaries, byProfileKey)
		if rollup.Health != sveltos.HealthFailed || rollup.Conflicts != 1 {
			t.Errorf("cp-apps rollup = %+v, want HealthFailed & Conflicts=1", rollup)
		}

		// Verify ClusterPromotion & PromotionHealth diagnostics.
		if len(snap.Promotions) != 1 {
			t.Fatalf("expected 1 ClusterPromotion, got %d", len(snap.Promotions))
		}
		promo := snap.Promotions[0]
		if promo.Name != "progressive-rollout" || len(promo.Stages) != 2 {
			t.Fatalf("unexpected ClusterPromotion: %+v", promo)
		}
		if promo.Stages[1].TriggerType != "manual" || promo.Stages[1].ManualApproved {
			t.Errorf("production stage = %+v, want manual & unapproved", promo.Stages[1])
		}
		if lvl, _ := sveltos.PromotionHealth(promo); lvl != sveltos.HealthWarning {
			t.Errorf("promotion health = %v, want Warning (waiting for manual approval)", lvl)
		}

		// Namespace-scoped Fetch("prod"): filters namespaced resources to prod, preserves ClusterProfiles.
		prodSnap, err := client.Fetch(ctx, "prod")
		if err != nil {
			t.Fatalf("Fetch(prod): %v", err)
		}
		var clusterProfileCount, prodProfileCount int
		for _, p := range prodSnap.Profiles {
			if p.Kind == "ClusterProfile" {
				clusterProfileCount++
				continue
			}
			if p.Namespace != "prod" {
				t.Errorf("namespace-scoped Fetch(prod) returned Profile from %q: %s", p.Namespace, p.Name)
			}
			prodProfileCount++
		}
		if clusterProfileCount != 2 {
			t.Errorf("expected 2 cluster-scoped ClusterProfiles preserved in Fetch(prod), got %d", clusterProfileCount)
		}
		if prodProfileCount != 1 {
			t.Errorf("expected 1 prod Profile in Fetch(prod), got %d", prodProfileCount)
		}
		if len(prodSnap.Summaries) != 1 || prodSnap.Summaries[0].Namespace != "prod" {
			t.Errorf("expected only 1 prod ClusterSummary in Fetch(prod), got %+v", prodSnap.Summaries)
		}
		if len(prodSnap.Clusters) != 1 || prodSnap.Clusters[0].Namespace != "prod" {
			t.Errorf("expected only 1 prod SveltosCluster in Fetch(prod), got %+v", prodSnap.Clusters)
		}
		if len(prodSnap.Promotions) != 1 {
			t.Errorf("expected cluster-scoped ClusterPromotion preserved in Fetch(prod), got %d", len(prodSnap.Promotions))
		}
	})

	// 4. Test Watch mode (Watch): initial snapshot, create, status update, delete, cancel closes channel.
	t.Run("WatchMode_LiveStream", func(t *testing.T) {
		watchCtx, watchCancel := context.WithCancel(ctx)
		defer watchCancel()

		ch, err := client.Watch(watchCtx, "")
		if err != nil {
			t.Fatalf("Watch: %v", err)
		}

		// Initial snapshot must arrive immediately with ModeWatch and connected.
		initSnap := waitForSnapshot(t, ch, 2*time.Second, "initial watch snapshot", func(s sveltos.Snapshot) bool {
			return s.Mode == sveltos.ModeWatch && s.WatchState == "connected"
		})
		if len(initSnap.Profiles) != 4 {
			t.Fatalf("initial watch snapshot expected 4 profiles, got %d", len(initSnap.Profiles))
		}

		// Creating a new Profile triggers a live watch update within 2s.
		_, err = srv.dyn.Resource(gvrProfiles).Namespace("prod").Create(ctx, &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "config.projectsveltos.io/v1beta1",
				"kind":       "Profile",
				"metadata": map[string]any{
					"name":      "live-watch-profile",
					"namespace": "prod",
				},
				"spec": map[string]any{
					"syncMode": "Continuous",
				},
			},
		}, metav1.CreateOptions{})
		if err != nil {
			t.Fatalf("create live-watch-profile: %v", err)
		}

		waitForSnapshot(t, ch, 2*time.Second, "created Profile live-watch-profile", func(s sveltos.Snapshot) bool {
			for _, p := range s.Profiles {
				if p.Kind == "Profile" && p.Namespace == "prod" && p.Name == "live-watch-profile" {
					return true
				}
			}
			return false
		})

		// Updating ClusterSummary status (fixing failed Helm feature to Provisioned) triggers live watch update.
		csObj, err := srv.dyn.Resource(gvrClusterSummaries).Namespace("prod").Get(ctx, "cp-apps-sveltos-eu-west-1", metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get ClusterSummary for status update: %v", err)
		}
		csObj.Object["status"] = map[string]any{
			"dependencies": "all dependencies deployed",
			"featureSummaries": []any{
				map[string]any{
					"featureID": "Resources",
					"status":    "Provisioned",
				},
				map[string]any{
					"featureID": "Helm",
					"status":    "Provisioned",
				},
			},
			"helmReleaseSummaries": []any{
				map[string]any{
					"releaseName":      "ingress-nginx",
					"releaseNamespace": "ingress",
					"status":           "Managing",
					"chartName":        "ingress-nginx/ingress-nginx",
					"chartVersion":     "4.11.0",
				},
			},
		}
		if _, err := srv.dyn.Resource(gvrClusterSummaries).Namespace("prod").UpdateStatus(ctx, csObj, metav1.UpdateOptions{}); err != nil {
			t.Fatalf("UpdateStatus ClusterSummary: %v", err)
		}

		updatedSnap := waitForSnapshot(t, ch, 2*time.Second, "ClusterSummary Helm status fixed to Provisioned", func(s sveltos.Snapshot) bool {
			for _, cs := range s.Summaries {
				if cs.Namespace == "prod" && cs.Name == "cp-apps-sveltos-eu-west-1" {
					for _, fs := range cs.FeatureSummaries {
						if fs.FeatureID == "Helm" && fs.Status == sveltos.StatusProvisioned {
							lvl, _ := sveltos.SummaryHealth(cs)
							return lvl == sveltos.HealthHealthy
						}
					}
				}
			}
			return false
		})
		if updatedSnap.WatchEvents == 0 {
			t.Errorf("expected WatchEvents > 0 after live updates")
		}

		// Deleting the Profile triggers a live watch update removing it.
		if err := srv.dyn.Resource(gvrProfiles).Namespace("prod").Delete(ctx, "live-watch-profile", metav1.DeleteOptions{}); err != nil {
			t.Fatalf("delete live-watch-profile: %v", err)
		}

		waitForSnapshot(t, ch, 2*time.Second, "deleted Profile live-watch-profile", func(s sveltos.Snapshot) bool {
			for _, p := range s.Profiles {
				if p.Kind == "Profile" && p.Namespace == "prod" && p.Name == "live-watch-profile" {
					return false
				}
			}
			return true
		})

		// Cancelling the watch context cleanly closes the update channel.
		watchCancel()
		closeDeadline := time.NewTimer(5 * time.Second)
		defer closeDeadline.Stop()
		for {
			select {
			case _, ok := <-ch:
				if !ok {
					return
				}
			case <-closeDeadline.C:
				t.Fatalf("watch channel did not close after context cancellation")
			}
		}
	})

	// 5. Test Day-2 Mutations & Read-Only rejection.
	t.Run("Day2_Mutations", func(t *testing.T) {
		// Redeploy patches profile.projectsveltos.io/redeploy on ClusterProfile.
		if err := client.Redeploy(ctx, "ClusterProfile", "", "cp-apps"); err != nil {
			t.Fatalf("Redeploy ClusterProfile: %v", err)
		}
		cpObj, err := srv.dyn.Resource(gvrClusterProfiles).Get(ctx, "cp-apps", metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get cp-apps after Redeploy: %v", err)
		}
		redeployVal := cpObj.GetAnnotations()[sveltos.AnnotationRedeploy]
		if redeployVal == "" {
			t.Fatalf("expected %s annotation to be set on cp-apps", sveltos.AnnotationRedeploy)
		}
		if _, err := time.Parse(time.RFC3339Nano, redeployVal); err != nil {
			t.Errorf("redeploy annotation %q is not valid RFC3339Nano: %v", redeployVal, err)
		}

		// TogglePause sets and removes profile.projectsveltos.io/paused on Profile.
		if err := client.TogglePause(ctx, "Profile", "prod", "payments-profile", true); err != nil {
			t.Fatalf("TogglePause(Profile, true): %v", err)
		}
		profObj, err := srv.dyn.Resource(gvrProfiles).Namespace("prod").Get(ctx, "payments-profile", metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get payments-profile after pause: %v", err)
		}
		if profObj.GetAnnotations()[sveltos.AnnotationPaused] != "true" {
			t.Fatalf("expected %s=true on payments-profile, got annotations=%v", sveltos.AnnotationPaused, profObj.GetAnnotations())
		}
		if !sveltos.ParseProfile(profObj).Paused {
			t.Errorf("ParseProfile expected Paused=true")
		}

		if err := client.TogglePause(ctx, "Profile", "prod", "payments-profile", false); err != nil {
			t.Fatalf("TogglePause(Profile, false): %v", err)
		}
		profObj, err = srv.dyn.Resource(gvrProfiles).Namespace("prod").Get(ctx, "payments-profile", metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get payments-profile after unpause: %v", err)
		}
		if _, exists := profObj.GetAnnotations()[sveltos.AnnotationPaused]; exists {
			t.Fatalf("expected %s annotation removed on unpause, got annotations=%v", sveltos.AnnotationPaused, profObj.GetAnnotations())
		}
		if sveltos.ParseProfile(profObj).Paused {
			t.Errorf("ParseProfile expected Paused=false after unpause")
		}

		// TogglePause sets spec.paused on SveltosCluster.
		if err := client.TogglePause(ctx, "SveltosCluster", "prod", "eu-west-1", true); err != nil {
			t.Fatalf("TogglePause(SveltosCluster, true): %v", err)
		}
		clObj, err := srv.dyn.Resource(gvrSveltosClusters).Namespace("prod").Get(ctx, "eu-west-1", metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get eu-west-1 after pause: %v", err)
		}
		paused, found, err := unstructured.NestedBool(clObj.Object, "spec", "paused")
		if err != nil || !found || !paused {
			t.Fatalf("expected spec.paused=true on eu-west-1, got paused=%v found=%v err=%v", paused, found, err)
		}
		if err := client.TogglePause(ctx, "SveltosCluster", "prod", "eu-west-1", false); err != nil {
			t.Fatalf("TogglePause(SveltosCluster, false): %v", err)
		}
		clObj, err = srv.dyn.Resource(gvrSveltosClusters).Namespace("prod").Get(ctx, "eu-west-1", metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get eu-west-1 after unpause: %v", err)
		}
		if sveltos.ParseSveltosCluster(clObj).Paused {
			t.Errorf("expected eu-west-1 Paused=false after unpause")
		}

		// ApprovePromotion sets spec.stages[i].trigger.manual.approved = true on ClusterPromotion.
		if err := client.ApprovePromotion(ctx, "progressive-rollout", "production"); err != nil {
			t.Fatalf("ApprovePromotion: %v", err)
		}
		promoObj, err := srv.dyn.Resource(gvrClusterPromotions).Get(ctx, "progressive-rollout", metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get progressive-rollout after ApprovePromotion: %v", err)
		}
		parsedPromo := sveltos.ParseClusterPromotion(promoObj)
		if len(parsedPromo.Stages) < 2 || !parsedPromo.Stages[1].ManualApproved {
			t.Fatalf("expected production stage ManualApproved=true, got %+v", parsedPromo.Stages)
		}

		// Approving a non-manual stage should return an error.
		if err := client.ApprovePromotion(ctx, "progressive-rollout", "staging"); err == nil {
			t.Errorf("expected error approving auto stage, got nil")
		}

		// Read-only client rejects every mutation without modifying cluster state.
		roClient, err := NewFromConfig(srv.restCfg, "ro-ctx", true)
		if err != nil {
			t.Fatalf("NewFromConfig(readOnly): %v", err)
		}
		if err := roClient.Redeploy(ctx, "ClusterProfile", "", "cp-base"); err == nil {
			t.Errorf("read-only Redeploy succeeded, expected error")
		}
		if err := roClient.TogglePause(ctx, "Profile", "prod", "payments-profile", true); err == nil {
			t.Errorf("read-only TogglePause(Profile) succeeded, expected error")
		}
		if err := roClient.TogglePause(ctx, "SveltosCluster", "prod", "eu-west-1", true); err == nil {
			t.Errorf("read-only TogglePause(SveltosCluster) succeeded, expected error")
		}
		if err := roClient.ApprovePromotion(ctx, "progressive-rollout", "production"); err == nil {
			t.Errorf("read-only ApprovePromotion succeeded, expected error")
		}

		// Confirm read-only rejection left cp-base untouched.
		baseObj, err := srv.dyn.Resource(gvrClusterProfiles).Get(ctx, "cp-base", metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get cp-base: %v", err)
		}
		if baseObj.GetAnnotations()[sveltos.AnnotationRedeploy] != "" {
			t.Errorf("cp-base was unexpectedly mutated in read-only mode")
		}
	})

	// 6. Test Kubeconfig Contexts & Switching.
	t.Run("Kubeconfig_ContextsAndSwitch", func(t *testing.T) {
		kcPath := filepath.Join(t.TempDir(), "kubeconfig.yaml")
		kcContent := fmt.Sprintf(`apiVersion: v1
kind: Config
current-context: ctx-a
clusters:
- name: real-envtest
  cluster:
    server: %s
    certificate-authority: %s
users:
- name: admin-user
  user:
    client-certificate: %s
    client-key: %s
contexts:
- name: ctx-a
  context:
    cluster: real-envtest
    user: admin-user
    namespace: prod
- name: ctx-b
  context:
    cluster: real-envtest
    user: admin-user
    namespace: staging
`, srv.serverURL, srv.caCertPath, srv.clientCert, srv.clientKey)

		if err := os.WriteFile(kcPath, []byte(kcContent), 0o600); err != nil {
			t.Fatalf("write kubeconfig: %v", err)
		}

		kcClient, err := NewKubeClient(kcPath, "", false)
		if err != nil {
			t.Fatalf("NewKubeClient: %v", err)
		}
		if kcClient.Context() != "ctx-a" {
			t.Fatalf("expected initial context ctx-a, got %q", kcClient.Context())
		}

		ctxs, err := kcClient.Contexts()
		if err != nil {
			t.Fatalf("Contexts: %v", err)
		}
		if len(ctxs) != 2 {
			t.Fatalf("expected 2 contexts, got %d: %+v", len(ctxs), ctxs)
		}
		if ctxs[0].Name != "ctx-a" || !ctxs[0].Current || ctxs[0].Namespace != "prod" {
			t.Errorf("unexpected ctx-a info: %+v", ctxs[0])
		}
		if ctxs[1].Name != "ctx-b" || ctxs[1].Current || ctxs[1].Namespace != "staging" {
			t.Errorf("unexpected ctx-b info: %+v", ctxs[1])
		}

		// Switch to ctx-b and verify Context(), Contexts(), and Fetch().
		if err := kcClient.SwitchContext(ctx, "ctx-b"); err != nil {
			t.Fatalf("SwitchContext(ctx-b): %v", err)
		}
		if kcClient.Context() != "ctx-b" {
			t.Fatalf("expected active context ctx-b after switch, got %q", kcClient.Context())
		}

		ctxs, err = kcClient.Contexts()
		if err != nil {
			t.Fatalf("Contexts after switch: %v", err)
		}
		if ctxs[0].Current || !ctxs[1].Current {
			t.Errorf("expected ctx-b to be current after switch, got %+v", ctxs)
		}

		snap, err := kcClient.Fetch(ctx, "")
		if err != nil {
			t.Fatalf("Fetch after SwitchContext(ctx-b): %v", err)
		}
		if snap.Context != "ctx-b" {
			t.Errorf("expected snapshot Context=ctx-b, got %q", snap.Context)
		}
		if len(snap.Profiles) != 4 || len(snap.Clusters) != 2 || len(snap.Promotions) != 1 {
			t.Errorf("unexpected snapshot counts after switch: profiles=%d clusters=%d promotions=%d",
				len(snap.Profiles), len(snap.Clusters), len(snap.Promotions))
		}

		// Ensure unknown context fails cleanly.
		if err := kcClient.SwitchContext(ctx, "nonexistent-ctx"); err == nil {
			t.Errorf("expected SwitchContext(nonexistent-ctx) to fail, got nil")
		}
	})
}
