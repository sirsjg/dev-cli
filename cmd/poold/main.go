package main

import (
	"context"
	"devpool/internal/api"
	"devpool/internal/artifact"
	"devpool/internal/pool"
	"encoding/json"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func check(e error) {
	if e != nil {
		log.Fatal(e)
	}
}

func main() {
	repo := flag.String("repo", "", "approved local bare Git repository (main)")
	port := flag.String("port", "0", "loopback port, 0 selects an available port")
	names := flag.String("owners", strings.Join(api.DefaultOwners, ","), "comma-separated list of enrolled machine names")
	flag.Parse()
	owners := strings.Split(*names, ",")
	seen := map[string]bool{}
	for _, name := range owners {
		if !api.ValidOwner(name) || seen[name] {
			log.Fatal("owners must be unique lowercase names matching [a-z][a-z0-9_-]{0,31}")
		}
		seen[name] = true
	}
	ctx := context.Background()
	bare, e := artifact.Git(ctx, *repo, "rev-parse", "--is-bare-repository")
	if *repo == "" || e != nil || bare != "true" {
		log.Fatal("provide -repo with a local bare Git repository")
	}
	_, e = artifact.Git(ctx, *repo, "rev-parse", "--verify", "refs/heads/main^{commit}")
	check(e)
	check(os.MkdirAll(api.Dir(), 0700))
	info, e := os.Stat(api.Dir())
	check(e)
	if info.Mode().Perm()&0077 != 0 {
		log.Fatal("POOL_HOME must be private (0700)")
	}
	lock, e := os.OpenFile(filepath.Join(api.Dir(), "pool.lock"), os.O_CREATE|os.O_RDWR, 0600)
	check(e)
	defer lock.Close()
	check(syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	l, e := net.Listen("tcp4", "127.0.0.1:"+*port)
	check(e)
	s := &pool.Server{Pool: pool.New(time.Now, owners...), Repo: *repo, Bootstrap: map[string]string{}, Tokens: map[string]string{}}
	url := "http://" + l.Addr().String()
	for _, name := range owners {
		key := api.ID()
		s.Bootstrap[name] = key
		b, _ := json.Marshal(api.Config{URL: url, Token: key})
		check(os.WriteFile(filepath.Join(api.Dir(), name+".config"), b, 0600))
	}
	go s.Sweep(ctx)
	log.Println("Local agent pool · orders-api ·", url)
	server := http.Server{Handler: s, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second}
	check(server.Serve(l))
}
