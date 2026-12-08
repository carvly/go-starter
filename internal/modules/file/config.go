package file

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

	"golang.org/x/net/publicsuffix"

	"app.local/internal/config"
	"app.local/internal/platform/objectstore/s3"
)

// AliyunOSS 是阿里云 OSS 的配置，外部凭证按外部系统命名（ALIYUN_OSS_*）。
type AliyunOSS struct {
	AccessKeyID     string `yaml:"-"`
	AccessKeySecret string `yaml:"-"`
	Region          string `yaml:"-"`
	// PrivateBucket 放暂存区和私有文件，PublicBucket 只放已发布的公开文件。
	PrivateBucket string `yaml:"-"`
	PublicBucket  string `yaml:"-"`
	// Endpoint 为空时是 oss-<Region>.aliyuncs.com（表单直传用它）；InternalEndpoint 为空时同 Endpoint，同地域 ECS 上可填
	// oss-<Region>-internal.aliyuncs.com 让服务端调用走内网。
	Endpoint         string `yaml:"-"`
	InternalEndpoint string `yaml:"-"`
}

func (a AliyunOSS) any() bool {
	return a.AccessKeyID != "" || a.AccessKeySecret != "" || a.Region != "" || a.PrivateBucket != "" || a.PublicBucket != "" ||
		a.Endpoint != "" || a.InternalEndpoint != ""
}

// S3 是 S3 兼容服务的配置（S3_*）。只支持同时满足表单直传、带 ETag 条件的读、复制时目标禁止覆盖的服务商，逐家核对的
// 结论见 docs/file.md 的"服务商"；启动检查会实测禁止覆盖，不满足的启动失败。
type S3 struct {
	AccessKeyID     string `yaml:"-"`
	SecretAccessKey string `yaml:"-"`
	Region          string `yaml:"-"`
	PrivateBucket   string `yaml:"-"`
	PublicBucket    string `yaml:"-"`
	// Endpoint 是浏览器表单直传的地址（scheme://host[:port]），为空时是 https://s3.<Region>.amazonaws.com；
	// InternalEndpoint 是服务端调用的地址，为空时同 Endpoint。
	Endpoint         string `yaml:"-"`
	InternalEndpoint string `yaml:"-"`
	// PathStyle 用 <endpoint>/<bucket> 寻址，否则用 <bucket>.<endpoint 的主机>。
	PathStyle bool `yaml:"-"`
}

func (a S3) any() bool {
	return a.AccessKeyID != "" || a.SecretAccessKey != "" || a.Region != "" || a.PrivateBucket != "" || a.PublicBucket != "" ||
		a.Endpoint != "" || a.InternalEndpoint != "" || a.PathStyle
}

// Config 是 file 的配置。服务商至多配一个；都没配时模块照常运行：上传接口返回 503 file_storage_unavailable，已有文件
// 解析为"不存在"。已有文件的 object_key 不带服务商和 Bucket，换服务商要先把对象原样迁过去。
type Config struct {
	AliyunOSS AliyunOSS `yaml:"-"`
	S3        S3        `yaml:"-"`
	// PublicBaseURL 是公开文件的域名（CDN 或 OSS 自定义域名），不能与前台、后台页面同站。
	PublicBaseURL string `yaml:"public_base_url"`
	// UserDailyUploads、UserDailyBytes 是每个上传者每 UTC 日最多申请的次数和字节数，DailyBytesBudget 是全站每 UTC 日最多
	// 申请的字节数，用完返回 503；0 表示不限。
	UserDailyUploads int64 `yaml:"user_daily_uploads"`
	UserDailyBytes   int64 `yaml:"user_daily_bytes"`
	DailyBytesBudget int64 `yaml:"daily_bytes_budget"`
}

func DefaultConfig() Config {
	return Config{UserDailyUploads: 100, UserDailyBytes: 200 << 20, DailyBytesBudget: 20 << 30}
}

// StorageConfigured 报告是否配置了对象存储服务商。
func (c Config) StorageConfigured() bool { return c.AliyunOSS.any() || c.S3.any() }

// storage 是配置的服务商的环境变量前缀和 Bucket；没配时 prefix 为空。
func (c Config) storage() (prefix, private, public string) {
	switch {
	case c.AliyunOSS.any():
		return "ALIYUN_OSS_", c.AliyunOSS.PrivateBucket, c.AliyunOSS.PublicBucket
	case c.S3.any():
		return "S3_", c.S3.PrivateBucket, c.S3.PublicBucket
	}
	return "", "", ""
}

// publicBucket 报告是否配了公开 Bucket。
func (c Config) publicBucket() bool {
	_, _, public := c.storage()
	return public != ""
}

// LoadConfig 读 file 段、FILE_*、ALIYUN_OSS_* 和 S3_* 环境变量。
func LoadConfig(src *config.Source) (Config, error) {
	cfg := DefaultConfig()
	if err := src.Section("file", &cfg); err != nil {
		return Config{}, fmt.Errorf("file config: %w", err)
	}
	for _, item := range []struct {
		name string
		out  any
	}{
		{"FILE_PUBLIC_BASE_URL", &cfg.PublicBaseURL},
		{"FILE_USER_DAILY_UPLOADS", &cfg.UserDailyUploads},
		{"FILE_USER_DAILY_BYTES", &cfg.UserDailyBytes},
		{"FILE_DAILY_BYTES_BUDGET", &cfg.DailyBytesBudget},
		{"ALIYUN_OSS_ACCESS_KEY_ID", &cfg.AliyunOSS.AccessKeyID},
		{"ALIYUN_OSS_ACCESS_KEY_SECRET", &cfg.AliyunOSS.AccessKeySecret},
		{"ALIYUN_OSS_REGION", &cfg.AliyunOSS.Region},
		{"ALIYUN_OSS_PRIVATE_BUCKET", &cfg.AliyunOSS.PrivateBucket},
		{"ALIYUN_OSS_PUBLIC_BUCKET", &cfg.AliyunOSS.PublicBucket},
		{"ALIYUN_OSS_ENDPOINT", &cfg.AliyunOSS.Endpoint},
		{"ALIYUN_OSS_INTERNAL_ENDPOINT", &cfg.AliyunOSS.InternalEndpoint},
		{"S3_ACCESS_KEY_ID", &cfg.S3.AccessKeyID},
		{"S3_SECRET_ACCESS_KEY", &cfg.S3.SecretAccessKey},
		{"S3_REGION", &cfg.S3.Region},
		{"S3_PRIVATE_BUCKET", &cfg.S3.PrivateBucket},
		{"S3_PUBLIC_BUCKET", &cfg.S3.PublicBucket},
		{"S3_ENDPOINT", &cfg.S3.Endpoint},
		{"S3_INTERNAL_ENDPOINT", &cfg.S3.InternalEndpoint},
		{"S3_PATH_STYLE", &cfg.S3.PathStyle},
	} {
		if err := src.Env(item.name, item.out); err != nil {
			return Config{}, fmt.Errorf("file config: %w", err)
		}
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate 检查配置自身是否一致。是否登记了公开用途、公开域名与页面是否同站，要等组合根登记用途、传入页面的 origin
// 之后才知道，在启动检查里做（见 Module.checkStartup）。
func (c Config) Validate() error {
	for name, v := range map[string]int64{
		"FILE_USER_DAILY_UPLOADS": c.UserDailyUploads, "FILE_USER_DAILY_BYTES": c.UserDailyBytes, "FILE_DAILY_BYTES_BUDGET": c.DailyBytesBudget,
	} {
		if v < 0 {
			return fmt.Errorf("file config: %s must be >= 0, got %d", name, v)
		}
	}
	if c.PublicBaseURL != "" && !config.IsCanonicalOrigin(c.PublicBaseURL) {
		return fmt.Errorf("file config: FILE_PUBLIC_BASE_URL must be a canonical origin (scheme://host[:port]), got %q", c.PublicBaseURL)
	}
	if c.AliyunOSS.any() && c.S3.any() {
		return fmt.Errorf("file config: both ALIYUN_OSS_* and S3_* are set; configure one object storage provider")
	}
	prefix, private, public := c.storage()
	if prefix == "" {
		if c.PublicBaseURL != "" {
			return fmt.Errorf("file config: FILE_PUBLIC_BASE_URL is set but no object storage provider is configured (ALIYUN_OSS_* or S3_*)")
		}
		return nil
	}
	required := map[string]string{prefix + "PRIVATE_BUCKET": private}
	if c.AliyunOSS.any() {
		o := c.AliyunOSS
		required["ALIYUN_OSS_ACCESS_KEY_ID"], required["ALIYUN_OSS_ACCESS_KEY_SECRET"], required["ALIYUN_OSS_REGION"] = o.AccessKeyID, o.AccessKeySecret, o.Region
	} else {
		o := c.S3
		required["S3_ACCESS_KEY_ID"], required["S3_SECRET_ACCESS_KEY"], required["S3_REGION"] = o.AccessKeyID, o.SecretAccessKey, o.Region
	}
	var missing []string
	for name, v := range required {
		if v == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return fmt.Errorf("file config: object storage is partly configured, missing %s (set all of them, or none to disable uploads)",
			strings.Join(missing, ", "))
	}
	if (public == "") != (c.PublicBaseURL == "") {
		return fmt.Errorf("file config: %sPUBLIC_BUCKET and FILE_PUBLIC_BASE_URL must be set together", prefix)
	}
	if public != "" && public == private {
		return fmt.Errorf("file config: %sPUBLIC_BUCKET must differ from %sPRIVATE_BUCKET", prefix, prefix)
	}
	if c.S3.any() {
		if err := c.s3Config().Validate(); err != nil {
			return fmt.Errorf("file config: S3_ENDPOINT / S3_INTERNAL_ENDPOINT: %w", err)
		}
	}
	return nil
}

func (c Config) s3Config() s3.Config {
	o := c.S3
	return s3.Config{AccessKeyID: o.AccessKeyID, SecretAccessKey: o.SecretAccessKey, Region: o.Region, Endpoint: o.Endpoint,
		InternalEndpoint: o.InternalEndpoint, PathStyle: o.PathStyle}
}

// sameSite 报告 origin 与 pages 里的任何一个是否同站（可注册域名相同）。用户上传的内容和带会话的页面同站，就有 XSS、
// cookie 注入的风险。
func sameSite(origin string, pages []string) (string, bool) {
	site := func(o string) string {
		u, err := url.Parse(o)
		if err != nil {
			return ""
		}
		host := u.Hostname()
		if s, err := publicsuffix.EffectiveTLDPlusOne(host); err == nil {
			return s
		}
		return host
	}
	s := site(origin)
	for _, p := range pages {
		if p != "" && s != "" && site(p) == s {
			return p, true
		}
	}
	return "", false
}

// Redacted 是启动日志里的配置快照：密钥脱敏。
func (c Config) Redacted() map[string]any {
	mask := func(v string) string {
		if v == "" {
			return ""
		}
		return "***"
	}
	return map[string]any{
		"file_public_base_url":         c.PublicBaseURL,
		"file_user_daily_uploads":      c.UserDailyUploads,
		"file_user_daily_bytes":        c.UserDailyBytes,
		"file_daily_bytes_budget":      c.DailyBytesBudget,
		"aliyun_oss_access_key_id":     c.AliyunOSS.AccessKeyID,
		"aliyun_oss_access_key_secret": mask(c.AliyunOSS.AccessKeySecret),
		"aliyun_oss_region":            c.AliyunOSS.Region,
		"aliyun_oss_private_bucket":    c.AliyunOSS.PrivateBucket,
		"aliyun_oss_public_bucket":     c.AliyunOSS.PublicBucket,
		"aliyun_oss_endpoint":          c.AliyunOSS.Endpoint,
		"aliyun_oss_internal_endpoint": c.AliyunOSS.InternalEndpoint,
		"s3_access_key_id":             c.S3.AccessKeyID,
		"s3_secret_access_key":         mask(c.S3.SecretAccessKey),
		"s3_region":                    c.S3.Region,
		"s3_private_bucket":            c.S3.PrivateBucket,
		"s3_public_bucket":             c.S3.PublicBucket,
		"s3_endpoint":                  c.S3.Endpoint,
		"s3_internal_endpoint":         c.S3.InternalEndpoint,
		"s3_path_style":                c.S3.PathStyle,
	}
}
