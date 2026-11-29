package clusterssh

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

type Config struct {
	KeyPath, KnownHosts, User, Comment string
	Port                               int
	Timeout                            time.Duration
}

// RunCLI executes the cluster-ssh command-line entrypoint and returns an exit code.
func RunCLI(args []string) int {
	if len(args) < 1 || (args[0] != "check" && args[0] != "bootstrap") {
		fmt.Fprintln(os.Stderr, "usage: cluster-ssh check|bootstrap -key <file> -known-hosts <file> -nodes <ip,...> [-user root] [-port 22]")
		return 2
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var c Config
	fs.StringVar(&c.KeyPath, "key", "", "deployment private key (created on bootstrap when missing)")
	fs.StringVar(&c.KnownHosts, "known-hosts", "", "known_hosts file for the cluster nodes")
	fs.StringVar(&c.User, "user", "root", "SSH user")
	fs.IntVar(&c.Port, "port", 22, "SSH port")
	fs.StringVar(&c.Comment, "comment", "torchlink-deploy", "comment written with the public key")
	nodes := fs.String("nodes", "", "node addresses, comma separated")
	if err := fs.Parse(args[1:]); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	c.Timeout = 15 * time.Second
	if c.KeyPath == "" || c.KnownHosts == "" || *nodes == "" {
		fmt.Fprintln(os.Stderr, "-key, -known-hosts and -nodes are required")
		return 2
	}
	var addresses []string
	for _, a := range strings.Split(*nodes, ",") {
		if a = strings.TrimSpace(a); a != "" {
			addresses = append(addresses, a)
		}
	}
	var results map[string]error
	if args[0] == "check" {
		results = Check(c, addresses)
	} else {
		passwords, err := ReadPasswords(os.Stdin)
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 2
		}
		if results, err = Bootstrap(c, addresses, passwords); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			return 2
		}
	}
	failed := false
	for _, a := range addresses {
		if err := results[a]; err != nil {
			failed = true
			fmt.Printf("fail %s: %s\n", a, err)
		} else {
			fmt.Printf("ok %s\n", a)
		}
	}
	if failed {
		return 1
	}
	return 0
}

// ReadPasswords parses "default=..." and "<address>=..." lines.
func ReadPasswords(r io.Reader) (map[string]string, error) {
	out := map[string]string{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if k, v, ok := strings.Cut(line, "="); ok && k != "" && v != "" {
			out[strings.TrimSpace(k)] = v
		}
	}
	return out, sc.Err()
}

func (c Config) address(host string) string { return net.JoinHostPort(host, strconv.Itoa(c.Port)) }

func (c Config) hostKeys(mu *sync.Mutex) ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		mu.Lock()
		defer mu.Unlock()
		if _, err := os.Stat(c.KnownHosts); errors.Is(err, os.ErrNotExist) {
			if err = os.MkdirAll(filepath.Dir(c.KnownHosts), 0o700); err != nil {
				return err
			}
			if err = os.WriteFile(c.KnownHosts, nil, 0o600); err != nil {
				return err
			}
		}
		verify, err := knownhosts.New(c.KnownHosts)
		if err != nil {
			return err
		}
		err = verify(hostname, remote, key)
		var keyErr *knownhosts.KeyError
		if errors.As(err, &keyErr) && len(keyErr.Want) == 0 {
			f, ferr := os.OpenFile(c.KnownHosts, os.O_APPEND|os.O_WRONLY, 0o600)
			if ferr != nil {
				return ferr
			}
			defer f.Close()
			_, ferr = fmt.Fprintln(f, knownhosts.Line([]string{knownhosts.Normalize(hostname)}, key))
			return ferr
		}
		if errors.As(err, &keyErr) {
			return fmt.Errorf("host key of %s changed since it was first trusted (%s); if the node was reinstalled, remove its line from %s", hostname, ssh.FingerprintSHA256(key), c.KnownHosts)
		}
		return err
	}
}

func (c Config) signer() (ssh.Signer, error) {
	b, err := os.ReadFile(c.KeyPath)
	if err != nil {
		return nil, err
	}
	return ssh.ParsePrivateKey(b)
}

func (c Config) ensureKey() (ssh.Signer, error) {
	if s, err := c.signer(); err == nil {
		return s, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("deployment key %s: %w", c.KeyPath, err)
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	block, err := ssh.MarshalPrivateKey(priv, c.Comment)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(c.KeyPath), 0o700); err != nil {
		return nil, err
	}
	if err = os.WriteFile(c.KeyPath, pem.EncodeToMemory(block), 0o600); err != nil {
		return nil, err
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil, err
	}
	pub := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))) + " " + c.Comment + "\n"
	return signer, os.WriteFile(c.KeyPath+".pub", []byte(pub), 0o644)
}

func (c Config) dial(host string, mu *sync.Mutex, auth ...ssh.AuthMethod) (*ssh.Client, error) {
	return ssh.Dial("tcp", c.address(host), &ssh.ClientConfig{User: c.User, Auth: auth, HostKeyCallback: c.hostKeys(mu), Timeout: c.Timeout})
}

func Check(c Config, hosts []string) map[string]error {
	out := map[string]error{}
	signer, err := c.signer()
	var mu sync.Mutex
	for _, h := range hosts {
		if err != nil {
			out[h] = fmt.Errorf("no deployment key yet")
			continue
		}
		client, derr := c.dial(h, &mu, ssh.PublicKeys(signer))
		if derr != nil {
			out[h] = shortError(derr)
			continue
		}
		client.Close()
		out[h] = nil
	}
	return out
}

func Bootstrap(c Config, hosts []string, passwords map[string]string) (map[string]error, error) {
	signer, err := c.ensureKey()
	if err != nil {
		return nil, err
	}
	authorized := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))) + " " + c.Comment
	out := map[string]error{}
	var mu sync.Mutex
	for _, h := range hosts {
		if client, err := c.dial(h, &mu, ssh.PublicKeys(signer)); err == nil {
			client.Close()
			out[h] = nil
			continue
		}
		password := passwords[h]
		if password == "" {
			password = passwords["default"]
		}
		if password == "" {
			out[h] = fmt.Errorf("no password given for this node")
			continue
		}
		answer := func(_, _ string, questions []string, _ []bool) ([]string, error) {
			answers := make([]string, len(questions))
			for i := range answers {
				answers[i] = password
			}
			return answers, nil
		}
		client, err := c.dial(h, &mu, ssh.Password(password), ssh.KeyboardInteractive(answer))
		if err != nil {
			out[h] = shortError(err)
			continue
		}
		out[h] = install(client, authorized)
		client.Close()
		if out[h] != nil {
			continue
		}
		verify, err := c.dial(h, &mu, ssh.PublicKeys(signer))
		if err != nil {
			out[h] = fmt.Errorf("key installed but key login still fails (check sshd PubkeyAuthentication and %s's home permissions): %s", c.User, shortError(err))
			continue
		}
		verify.Close()
	}
	return out, nil
}

func install(client *ssh.Client, authorized string) error {
	session, err := client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	cmd := "umask 077; mkdir -p ~/.ssh && touch ~/.ssh/authorized_keys && chmod 700 ~/.ssh && chmod 600 ~/.ssh/authorized_keys && " +
		"(grep -qxF '" + authorized + "' ~/.ssh/authorized_keys || printf '%s\\n' '" + authorized + "' >> ~/.ssh/authorized_keys)"
	if out, err := session.CombinedOutput(cmd); err != nil {
		return fmt.Errorf("installing the key failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func shortError(err error) error {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "unable to authenticate"), strings.Contains(msg, "unexpected message type 51"):
		return errors.New("login refused (wrong password or user, or password login disabled in sshd)")
	case strings.Contains(msg, "i/o timeout"), strings.Contains(msg, "connection refused"), strings.Contains(msg, "no route to host"):
		return fmt.Errorf("cannot reach SSH: %s", msg)
	}
	return err
}
