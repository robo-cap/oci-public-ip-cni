package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/containernetworking/cni/pkg/skel"
	"github.com/containernetworking/cni/pkg/types"
	"github.com/containernetworking/cni/pkg/version"
	"github.com/robo-cap/oci-public-ip-cni/pkg/plugin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/tools/leaderelection"
	"k8s.io/client-go/tools/leaderelection/resourcelock"
	"k8s.io/klog/v2"
)

func main() {
	klog.InitFlags(nil)
	defer klog.Flush()
	if len(os.Args) > 1 && os.Args[1] == "install" {
		if err := runInstall(); err != nil {
			klog.ErrorS(err, "install failed")
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "reconcile" {
		if err := runReconcile(context.Background()); err != nil {
			klog.ErrorS(err, "reconcile failed")
			os.Exit(1)
		}
		return
	}
	skel.PluginMainFuncs(skel.CNIFuncs{
		Add:   cmdAdd,
		Check: cmdCheck,
		Del:   cmdDel,
	}, version.All, "oci reserved public IP wrapper")
}

func runInstall() error {
	binarySrc := getenv("PUBLIC_IP_CNI_BINARY_SRC", "/oci-public-ip")
	binaryDst := getenv("PUBLIC_IP_CNI_BINARY_DST", "/host/opt/cni/bin/oci-public-ip")
	configSrc := getenv("PUBLIC_IP_CNI_CONFIG_SRC", "/config/cni-conf.json")
	configDst := getenv("PUBLIC_IP_CNI_CONFIG_DST", "/host/etc/cni/net.d/10-oci.conflist")
	hostConfigDir := getenv("PUBLIC_IP_CNI_HOST_CONFIG_DIR", "/host/etc/oci-public-ip")
	tokenPath := getenv("PUBLIC_IP_CNI_TOKEN_PATH", "/var/run/secrets/kubernetes.io/serviceaccount/token")
	caPath := getenv("PUBLIC_IP_CNI_CA_PATH", "/var/run/secrets/kubernetes.io/serviceaccount/ca.crt")

	for {
		if err := copyFile(binarySrc, binaryDst, 0755); err != nil {
			return err
		}
		if err := backupOnce(configDst); err != nil {
			return err
		}
		if err := copyFile(configSrc, configDst, 0644); err != nil {
			return err
		}
		if err := writeHostKubeconfig(hostConfigDir, tokenPath, caPath); err != nil {
			return err
		}
		time.Sleep(5 * time.Minute)
	}
}

func runReconcile(ctx context.Context) error {
	nodeName := os.Getenv("NODE_NAME")
	kubeconfigPath := getenv("PUBLIC_IP_CNI_KUBECONFIG", "/etc/oci-public-ip/kubeconfig")
	ociAuthType := getenv("PUBLIC_IP_CNI_OCI_AUTH_TYPE", "instance_principal")
	interval := 30 * time.Second
	if raw := os.Getenv("PUBLIC_IP_CNI_RECONCILE_INTERVAL"); raw != "" {
		parsed, err := time.ParseDuration(raw)
		if err != nil {
			return fmt.Errorf("parse PUBLIC_IP_CNI_RECONCILE_INTERVAL: %w", err)
		}
		interval = parsed
	}
	reconciler, err := plugin.NewDefaultReconciler(kubeconfigPath, ociAuthType)
	for err != nil {
		klog.ErrorS(err, "waiting for reconciler dependencies")
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
		reconciler, err = plugin.NewDefaultReconciler(kubeconfigPath, ociAuthType)
	}
	if getenv("PUBLIC_IP_CNI_LEADER_ELECTION", "true") != "true" {
		return reconciler.Run(ctx, nodeName, interval)
	}
	cfg, err := kubeRESTConfig(kubeconfigPath)
	if err != nil {
		return err
	}
	client, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return fmt.Errorf("create leader-election kube client: %w", err)
	}
	namespace := getenv("POD_NAMESPACE", "kube-system")
	identity, err := os.Hostname()
	if err != nil || identity == "" {
		identity = fmt.Sprintf("pid-%d", os.Getpid())
	}
	lock := &resourcelock.LeaseLock{
		LeaseMeta: metav1.ObjectMeta{
			Name:      "oci-public-ip-cni-controller",
			Namespace: namespace,
		},
		Client: client.CoordinationV1(),
		LockConfig: resourcelock.ResourceLockConfig{
			Identity: identity,
		},
	}
	errCh := make(chan error, 1)
	leaderCtx, cancelLeader := context.WithCancel(ctx)
	defer cancelLeader()
	leaderelection.RunOrDie(leaderCtx, leaderelection.LeaderElectionConfig{
		Lock:            lock,
		LeaseDuration:   30 * time.Second,
		RenewDeadline:   20 * time.Second,
		RetryPeriod:     5 * time.Second,
		ReleaseOnCancel: true,
		Callbacks: leaderelection.LeaderCallbacks{
			OnStartedLeading: func(ctx context.Context) {
				klog.InfoS("started leading", "identity", identity)
				errCh <- reconciler.Run(ctx, nodeName, interval)
				cancelLeader()
			},
			OnStoppedLeading: func() {
				klog.InfoS("stopped leading", "identity", identity)
			},
			OnNewLeader: func(currentID string) {
				klog.InfoS("leader elected", "identity", currentID)
			},
		},
		Name: "oci-public-ip-cni-controller",
	})
	select {
	case err := <-errCh:
		return err
	default:
		return ctx.Err()
	}
}

func kubeRESTConfig(kubeconfigPath string) (*rest.Config, error) {
	cfg, err := rest.InClusterConfig()
	if err == nil {
		return cfg, nil
	}
	if envPath := os.Getenv("KUBECONFIG"); envPath != "" {
		kubeconfigPath = envPath
	}
	cfg, err = clientcmd.BuildConfigFromFlags("", kubeconfigPath)
	if err != nil {
		return nil, fmt.Errorf("load kubeconfig from %s: %w", kubeconfigPath, err)
	}
	return cfg, nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open %s: %w", src, err)
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return fmt.Errorf("create directory for %s: %w", dst, err)
	}
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return fmt.Errorf("open %s: %w", tmp, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return fmt.Errorf("copy %s to %s: %w", src, dst, err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("close %s: %w", tmp, err)
	}
	if err := os.Chmod(tmp, mode); err != nil {
		return fmt.Errorf("chmod %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		return fmt.Errorf("rename %s to %s: %w", tmp, dst, err)
	}
	return nil
}

func backupOnce(path string) error {
	backup := path + ".pre-oci-public-ip"
	if _, err := os.Stat(backup); err == nil {
		return nil
	}
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("stat %s: %w", path, err)
	}
	klog.InfoS("backing up existing CNI config before installing wrapper config", "path", path, "backup", backup)
	return copyFile(path, backup, 0644)
}

func writeHostKubeconfig(hostConfigDir, tokenPath, caPath string) error {
	host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
	if host == "" || port == "" {
		return fmt.Errorf("KUBERNETES_SERVICE_HOST and KUBERNETES_SERVICE_PORT are required")
	}
	if err := os.MkdirAll(hostConfigDir, 0755); err != nil {
		return fmt.Errorf("create host config directory: %w", err)
	}
	if err := copyFile(caPath, filepath.Join(hostConfigDir, "ca.crt"), 0644); err != nil {
		return err
	}
	if err := copyFile(tokenPath, filepath.Join(hostConfigDir, "token"), 0600); err != nil {
		return fmt.Errorf("copy service account token: %w", err)
	}
	kubeconfig := fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: in-cluster
  cluster:
    certificate-authority: /etc/oci-public-ip/ca.crt
    server: https://%s:%s
users:
- name: oci-public-ip-cni
  user:
    tokenFile: /etc/oci-public-ip/token
contexts:
- name: in-cluster
  context:
    cluster: in-cluster
    user: oci-public-ip-cni
current-context: in-cluster
`, host, port)
	path := filepath.Join(hostConfigDir, "kubeconfig")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(kubeconfig), 0600); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("rename %s to %s: %w", tmp, path, err)
	}
	return nil
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func cmdAdd(args *skel.CmdArgs) error {
	runner, conf, err := plugin.NewRunner(args.StdinData)
	if err != nil {
		return err
	}
	if err := runner.Add(context.Background(), args, conf); err != nil {
		return err
	}
	if conf.PrevResult == nil {
		return fmt.Errorf("missing prevResult; oci-public-ip must run after OCI IP allocation")
	}
	return types.PrintResult(conf.PrevResult, conf.CNIVersion)
}

func cmdCheck(args *skel.CmdArgs) error {
	runner, conf, err := plugin.NewRunner(args.StdinData)
	if err != nil {
		return err
	}
	return runner.Check(context.Background(), args, conf)
}

func cmdDel(args *skel.CmdArgs) error {
	runner, conf, err := plugin.NewRunner(args.StdinData)
	if err != nil {
		// Surface config/client errors so kubelet retries CNI DEL and operators
		// see cleanup failures instead of silently leaking OCI resources.
		klog.ErrorS(err, "DEL initialization failed")
		return err
	}
	return runner.Del(context.Background(), args, conf)
}
