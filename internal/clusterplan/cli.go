package clusterplan

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
)

// RunRenderCLI executes the cluster-render command-line entrypoint and returns an exit code.
func RunRenderCLI(args []string) int {
	fs := flag.NewFlagSet("cluster-render", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	inventory := fs.String("inventory", "", "集群清单 YAML")
	secretsPath := fs.String("secrets", "", "私有秘密文件（0600）")
	out := fs.String("out", "", "输出目录（默认 dist/cluster/<清单名>）")
	check := fs.Bool("check", false, "只校验清单（故障域、端口、连接预算），不需要秘密文件")
	initSecrets := fs.Bool("init-secrets", false, "秘密文件不存在或有缺项时随机生成（已有值不变），再渲染")
	printImages := fs.Bool("print-images", false, "按“键 镜像”逐行输出清单中的镜像后退出")
	noModeCheck := fs.Bool("no-mode-check", false, "不检查秘密文件的 POSIX 权限（Windows 绑定挂载显示为 0777，由脚本改用 ACL 保护）")
	generate := fs.Bool("generate", false, "按 -nodes 生成默认布局的清单并写入 -inventory（文件已存在则拒绝）")
	name := fs.String("name", "torchlink", "-generate：集群名称")
	nodes := fs.String("nodes", "", "-generate：节点 IP，逗号分隔，按 n1、n2… 顺序")
	video := fs.Bool("video", true, "-generate：部署摄像头直播媒体服务")
	capacityOn := fs.Bool("capacity", true, "-generate：部署容量测试模块（默认部署）")
	setCapacity := fs.String("set-capacity", "", "on|off：在 -inventory 中开启或关闭容量测试模块后退出")
	printNodes := fs.Bool("print-nodes", false, "按“名称 地址”逐行输出清单中的节点后退出")
	secretsStdin := fs.Bool("secrets-stdin", false, "-init-secrets：从标准输入读取 servicePassword=… 与 deepseekApiKey=…（不经命令行）")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	CheckSecretsMode = !*noModeCheck
	if *setCapacity != "" {
		if *setCapacity != "on" && *setCapacity != "off" {
			fmt.Fprintln(os.Stderr, "error: -set-capacity must be on or off")
			return 2
		}
		node, err := SetCapacity(*inventory, *setCapacity == "on")
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		if node != "" {
			fmt.Printf("capacity module on (node %s)\n", node)
		} else {
			fmt.Println("capacity module off")
		}
		return 0
	}
	if *generate {
		if err := GenerateInventoryFile(*inventory, *name, *nodes, *video, *capacityOn); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		return 0
	}
	if *printNodes {
		inv, err := Load(*inventory)
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		for _, n := range inv.Nodes {
			fmt.Printf("%s %s\n", n.Name, n.Address)
		}
		return 0
	}
	if *printImages {
		if err := listInventoryImages(*inventory); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		return 0
	}
	if *initSecrets {
		var in SecretInputs
		if *secretsStdin {
			var err error
			if in, err = ReadSecretInputs(os.Stdin); err != nil {
				fmt.Fprintln(os.Stderr, "error:", err)
				return 1
			}
		}
		generated, err := EnsureSecretsWith(*secretsPath, in)
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 1
		}
		if len(generated) > 0 {
			fmt.Printf("generated secrets in %s: %s (back this file up)\n", *secretsPath, strings.Join(generated, ", "))
		}
	}
	if err := RunRender(*inventory, *secretsPath, *out, *check); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	return 0
}

func GenerateInventoryFile(path, name, nodes string, video, capacity bool) error {
	if path == "" {
		return fmt.Errorf("-inventory names the file to write")
	}
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s already exists; edit it or remove it to generate a new layout", path)
	}
	var addresses []string
	for _, a := range strings.Split(nodes, ",") {
		if a = strings.TrimSpace(a); a != "" {
			addresses = append(addresses, a)
		}
	}
	inv, err := GenerateInventory(GenerateOptions{Name: name, Addresses: addresses, Video: video, Capacity: capacity})
	if err != nil {
		return err
	}
	b, err := MarshalInventory(inv)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err = os.WriteFile(path, b, 0o644); err != nil {
		return err
	}
	fmt.Printf("generated inventory %s: %d nodes\n", path, len(addresses))
	return nil
}

// ReadSecretInputs reads name=value lines; values never pass through argv.
func ReadSecretInputs(r io.Reader) (SecretInputs, error) {
	var in SecretInputs
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch k {
		case "servicePassword":
			in.ServicePassword = v
		case "deepseekApiKey":
			in.DeepSeekAPIKey = v
		}
	}
	return in, sc.Err()
}

func listInventoryImages(inventory string) error {
	inv, err := Load(inventory)
	if err != nil {
		return err
	}
	v := reflect.ValueOf(inv.Images)
	for i := 0; i < v.NumField(); i++ {
		if img := v.Field(i).String(); img != "" {
			key := strings.Split(v.Type().Field(i).Tag.Get("yaml"), ",")[0]
			fmt.Printf("%s %s\n", key, img)
		}
	}
	return nil
}

func RunRender(inventory, secretsPath, out string, check bool) error {
	inv, err := Load(inventory)
	if err != nil {
		return err
	}
	if check {
		budget, err := inv.Validate()
		if err != nil {
			return fmt.Errorf("inventory is invalid:\n%w", err)
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"valid": true, "placement": inv.Placement(), "postgresConnectionBudget": budget})
	}
	secrets, err := LoadSecrets(secretsPath)
	if err != nil {
		return err
	}
	files, err := Render(inv, secrets)
	if err != nil {
		return err
	}
	if out == "" {
		out = filepath.Join("dist", "cluster", inv.Name)
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		path := filepath.Join(out, filepath.FromSlash(name))
		if err = os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if strings.HasSuffix(name, ".env") || name == "init.env" {
			mode = 0o600
		}
		if err = os.WriteFile(path, files[name], mode); err != nil {
			return err
		}
		_ = os.Chmod(path, mode)
	}
	fmt.Printf("rendered %d files for %d nodes into %s\n", len(files), len(inv.Nodes), out)
	if secrets, _ := LoadSecrets(secretsPath); secrets.DeepSeekAPIKey == "" {
		fmt.Println("note: deepseekApiKey is empty; AI features stay unavailable until it is set (secrets file or 模型管理)")
	}
	return nil
}
