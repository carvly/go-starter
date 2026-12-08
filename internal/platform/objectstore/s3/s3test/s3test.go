//go:build integration

// Package s3test 为集成测试提供真实的 S3 兼容服务（MinIO）：每个测试进程启动一个容器，每个测试建自己的 Bucket。
package s3test

import (
	"context"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

// Image 固定为 MinIO 社区版最后一个发布的镜像：社区版此后不再发布二进制和镜像。拉不到 quay.io 时从镜像站拉取后
// docker tag 成这个名字（见 docs/agents/known-friction.md）。
const Image = "quay.io/minio/minio:RELEASE.2025-09-07T16-13-09Z"

const (
	AccessKeyID     = "s3test-access-key"
	SecretAccessKey = "s3test-secret-key"
	Region          = "us-east-1"
)

var (
	startContainer = sync.OnceValues(func() (*server, error) { return start(context.Background()) })
	bucketSeq      atomic.Int64
)

type server struct {
	c        testcontainers.Container
	endpoint string
}

// Server 是一个测试拿到的 MinIO：Endpoint 是 http://host:port，路径风格寻址。
type Server struct {
	Endpoint string
	srv      *server
}

// Start 返回本进程共用的 MinIO。
func Start(t *testing.T) *Server {
	t.Helper()
	s, err := startContainer()
	if err != nil {
		t.Fatalf("s3test: start minio: %v", err)
	}
	return &Server{Endpoint: s.endpoint, srv: s}
}

// Bucket 新建一个本测试独占的 Bucket 并返回名字。
func (s *Server) Bucket(t *testing.T) string {
	t.Helper()
	name := fmt.Sprintf("test-%d", bucketSeq.Add(1))
	s.mc(t, "mb", "local/"+name)
	return name
}

// SetVersioning 开启（enable）或暂停（suspend）Bucket 的版本控制。
func (s *Server) SetVersioning(t *testing.T, bucket, action string) {
	t.Helper()
	s.mc(t, "version", action, "local/"+bucket)
}

func (s *Server) mc(t *testing.T, args ...string) {
	t.Helper()
	code, out, err := s.srv.c.Exec(t.Context(), append([]string{"mc"}, args...))
	if err != nil || code != 0 {
		msg := ""
		if out != nil {
			b, _ := io.ReadAll(out)
			msg = string(b)
		}
		t.Fatalf("s3test: mc %v: exit %d %v %s", args, code, err, msg)
	}
}

func start(ctx context.Context) (*server, error) {
	c, err := testcontainers.Run(ctx, Image,
		testcontainers.WithCmd("server", "/data"),
		testcontainers.WithEnv(map[string]string{"MINIO_ROOT_USER": AccessKeyID, "MINIO_ROOT_PASSWORD": SecretAccessKey}),
		testcontainers.WithExposedPorts("9000/tcp"),
		testcontainers.WithWaitStrategy(wait.ForHTTP("/minio/health/live").WithPort("9000/tcp")),
	)
	if err != nil {
		return nil, err
	}
	endpoint, err := c.PortEndpoint(ctx, "9000/tcp", "http")
	if err != nil {
		return nil, err
	}
	code, out, err := c.Exec(ctx, []string{"mc", "alias", "set", "local", "http://127.0.0.1:9000", AccessKeyID, SecretAccessKey})
	if err != nil || code != 0 {
		b := []byte{}
		if out != nil {
			b, _ = io.ReadAll(out)
		}
		return nil, fmt.Errorf("mc alias set: exit %d %v %s", code, err, b)
	}
	return &server{c: c, endpoint: endpoint}, nil
}
