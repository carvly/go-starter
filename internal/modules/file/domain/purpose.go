package domain

import (
	"fmt"
	"slices"
	"strings"
)

// Purpose 是"谁可以上传、传什么、传多大、公开还是私有"的唯一声明，由使用它的业务模块声明、组合根翻译后登记。
type Purpose struct {
	// Name 进正式 key 前缀和 files.purpose，发布后不能改名；必须以声明它的模块名加下划线开头。
	Name     string
	Uploader OwnerKind
	Public   bool
	MaxBytes int64
	MIME     []string
}

// extensions 是允许登记的 MIME 和正式 key 的扩展名。可执行类型（image/svg+xml、text/html 等）不在表里，所以任何用途
// 都登记不了；新增类型时同时确认 http.DetectContentType 能识别它，否则确认时永远嗅探不符。
var extensions = map[string]string{
	"image/jpeg": ".jpg",
	"image/png":  ".png",
	"image/webp": ".webp",
	"image/gif":  ".gif",
}

// Purposes 是登记的用途，按名字查找。
type Purposes struct {
	byName map[string]Purpose
}

// Add 登记 module 声明的用途；名字重复、前缀不符、MIME 不在允许的表里或大小不合法时 panic。
func (p *Purposes) Add(module string, ps ...Purpose) {
	if p.byName == nil {
		p.byName = map[string]Purpose{}
	}
	for _, v := range ps {
		if !strings.HasPrefix(v.Name, module+"_") || len(v.Name) == len(module)+1 {
			panic(fmt.Sprintf("file: purpose %q must start with %q", v.Name, module+"_"))
		}
		if _, dup := p.byName[v.Name]; dup {
			panic(fmt.Sprintf("file: purpose %q registered twice", v.Name))
		}
		if v.Uploader != OwnerUser && v.Uploader != OwnerStaff {
			panic(fmt.Sprintf("file: purpose %q: unsupported uploader %q", v.Name, v.Uploader))
		}
		if v.MaxBytes <= 0 {
			panic(fmt.Sprintf("file: purpose %q: MaxBytes must be > 0", v.Name))
		}
		if len(v.MIME) == 0 {
			panic(fmt.Sprintf("file: purpose %q: MIME is required", v.Name))
		}
		for _, m := range v.MIME {
			if _, ok := extensions[m]; !ok {
				panic(fmt.Sprintf("file: purpose %q: MIME %q is not allowed (allowed: %v)", v.Name, m, allowedMIME()))
			}
		}
		v.MIME = slices.Clone(v.MIME)
		p.byName[v.Name] = v
	}
}

// Get 按名字查找用途。
func (p *Purposes) Get(name string) (Purpose, bool) {
	v, ok := p.byName[name]
	return v, ok
}

// HasPublic 报告是否登记了公开用途。
func (p *Purposes) HasPublic() bool {
	for _, v := range p.byName {
		if v.Public {
			return true
		}
	}
	return false
}

func allowedMIME() []string {
	out := make([]string, 0, len(extensions))
	for m := range extensions {
		out = append(out, m)
	}
	slices.Sort(out)
	return out
}
