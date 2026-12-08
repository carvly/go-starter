package domain

import (
	"errors"

	"app.local/internal/kit/errs"
)

// message 原样显示在客户端，所以用中文；Code 供客户端分支处理。
var (
	// ErrNotFound 也用于不属于当前上传者、已删除的文件：不向其他人暴露文件是否存在。
	ErrNotFound           = errs.New(errs.KindNotFound, "file_not_found", "文件不存在")
	ErrPurposeInvalid     = errs.New(errs.KindInvalid, "file_purpose_invalid", "不支持的上传用途")
	ErrTypeNotAllowed     = errs.New(errs.KindInvalid, "file_type_not_allowed", "不支持这种文件类型")
	ErrSizeInvalid        = errs.New(errs.KindInvalid, "file_size_invalid", "文件大小超出限制")
	ErrQuotaExceeded      = errs.New(errs.KindTooManyRequests, "file_upload_quota_exceeded", "今天上传的文件太多了，请明天再试")
	ErrBudgetExhausted    = errs.New(errs.KindUnavailable, "file_upload_unavailable", "上传暂时不可用，请稍后再试")
	ErrStorageUnavailable = errs.New(errs.KindUnavailable, "file_storage_unavailable", "文件上传暂时不可用")
	ErrUploadExpired      = errs.New(errs.KindConflict, "file_upload_expired", "上传已过期，请重新上传")
	ErrAttemptsExceeded   = errs.New(errs.KindConflict, "file_complete_attempts_exceeded", "确认次数过多，请重新上传")
	ErrNotUploaded        = errs.New(errs.KindConflict, "file_not_uploaded", "文件还没有上传完成")
	ErrContentChanged     = errs.New(errs.KindConflict, "file_content_changed", "文件在检查时被替换，请重新确认")
	ErrContentRejected    = errs.New(errs.KindInvalid, "file_content_rejected", "文件内容与声明的类型或大小不符，请重新上传")

	// ErrNotUsable 是业务使用文件时校验不通过：不属于该上传者、用途不符或还没有发布。只经组合根适配器翻译成业务模块
	// 自己的错误，不直接返回给客户端。
	ErrNotUsable = errs.New(errs.KindInternal, "file_not_usable", "file is not usable")
)

// 对象存储的结果，由 ObjectStore 的实现返回（服务商的错误在模块根包的适配器里翻译成这些）。
var (
	ErrObjectNotFound      = errors.New("file: object not found")
	ErrPreconditionFailed  = errors.New("file: object etag precondition failed")
	ErrObjectAlreadyExists = errors.New("file: object already exists")
)
