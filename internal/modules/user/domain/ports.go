package domain

import (
	"context"
	"log/slog"
	"time"

	"app.local/internal/kit/page"
	"app.local/internal/kit/uow"
	"app.local/internal/modules/user/events"
)

// ProfileUpdate 是 PATCH /v1/me 要改的资料，nil 表示不改。AvatarURL 和 AvatarFileID 最多一个非 nil：改外链头像时清掉上传
// 的头像。
type ProfileUpdate struct {
	DisplayName  *string
	AvatarURL    *string
	AvatarFileID *string
}

// AvatarFiles 是上传头像用到的文件能力，由组合根用 file 模块实现、经 Module.SetFiles 登记；没有登记时上传头像不可用，
// 已有的上传头像解析不到、退回外链。只读，不在事务里调用。
type AvatarFiles interface {
	// UsableAvatar 校验文件由该用户上传、用途是头像且已发布，不满足返回 ErrAvatarFileInvalid。
	UsableAvatar(ctx context.Context, userID, fileID string) error
	// AvatarURLs 批量解析头像地址，解析不到（不存在、未发布、已删除）的不在结果里。
	AvatarURLs(ctx context.Context, fileIDs []string) (map[string]string, error)
}

// Repository 由本模块的 postgres 子包实现，管 users 表。
type Repository interface {
	Create(ctx context.Context, v *User) error
	GetByID(ctx context.Context, id string) (*User, error)
	ListByIDs(ctx context.Context, ids []string) ([]*User, error)
	// TouchLogin 更新 active 账号的最近登录时间；账号不存在或不是 active 返回 ErrNotFound。这条 UPDATE 同时锁住
	// 用户行，同一账号的并发登录在登录事务里排队，会话策略据此看到彼此的会话。
	TouchLogin(ctx context.Context, id string) (*User, error)
	// List 是后台列表：只放有值的筛选条件，按 s 排序后再按 id 排，总数封顶在 page.MaxTotal。
	List(ctx context.Context, f UserFilter, s page.Sort, p page.Request) (page.Result[*User], error)
	// Enable 是动作"启用"：条件和更新写在同一条 SQL 里；不存在返回 ErrNotFound，条件不满足返回 ErrInvalidState。
	Enable(ctx context.Context, id string) (*User, error)
	// Disable 是动作"停用"：状态从 active 改为 disabled；不存在返回 ErrNotFound，状态不是 active 返回
	// ErrInvalidState。吊销会话由 Service 在同一个事务里随后执行（见 Service.Disable）。
	Disable(ctx context.Context, id string) (*User, error)
	// UpdateProfile 是 PATCH /v1/me：nil 表示不改该字段；改 AvatarURL 时清掉 AvatarFileID。只改 active 账号，否则返回
	// ErrNotFound。
	UpdateProfile(ctx context.Context, id string, u ProfileUpdate) (*User, error)
	// MarkDeleted 是注销：状态改为 deleted 并清空昵称、头像（密码第二期再加 password_hash）。
	MarkDeleted(ctx context.Context, id string) error
	// LockActive 在当前事务里锁住 active 账号的行（SELECT ... FOR UPDATE）；账号不存在或不是 active 返回 ErrNotFound。
	// 绑定、解绑用它和停用、注销串行：锁顺序都是 users → identities / sessions。只能在事务里调用。
	LockActive(ctx context.Context, id string) (*User, error)
}

// IdentityRepository 管 user_identities 表。
type IdentityRepository interface {
	GetByProviderSubject(ctx context.Context, provider, subject string) (*Identity, error)
	GetByUserAndProvider(ctx context.Context, userID, provider string) (*Identity, error)
	ListByUser(ctx context.Context, userID string) ([]*Identity, error)
	// PageByUser 按 created_at、id 倒序分页；cursor 为空表示第一页，非法时返回
	// ErrInvalidCursor；nextCursor 为空表示没有下一页。
	PageByUser(ctx context.Context, userID, cursor string, limit int) (items []*Identity, nextCursor string, err error)
	Create(ctx context.Context, v *Identity) error
	// Replace 把账号在 provider 下的旧登录方式换成新的（subject/profile 不同），
	// 和写操作在同一事务里；返回新行。
	Replace(ctx context.Context, userID, provider string, v *Identity) (*Identity, error)
	Delete(ctx context.Context, id string) error
	// TouchLogin 更新 last_login_at 和 profile（第三方昵称头像可能变）。
	TouchLogin(ctx context.Context, id string, profile map[string]any) error
}

// WeChatOpenIDRepository 管 wechat_openids 表。
type WeChatOpenIDRepository interface {
	Get(ctx context.Context, userID, appid string) (string, error)
	// Upsert 按 (appid, openid) 和 (user_id, appid) 两个唯一约束 upsert：
	// 同一个 unionid 从不同入口进来时维护各入口的 openid。
	Upsert(ctx context.Context, userID, appid, openid string) error
	// DeleteByUser 删除该账号的全部 openid：解绑微信、注销、换成另一个 unionid 时用。
	DeleteByUser(ctx context.Context, userID string) error
}

// SessionRepository 管 user_sessions 表。
type SessionRepository interface {
	Create(ctx context.Context, v *Session) error
	// GetValid 按 sid 查会话并带 users.status：存在、未吊销、未过期、未空闲超时且账号
	// active 才返回；查不到或账号不是 active 返回 ErrSessionNotFound（调用方当 401 处理；
	// 查询失败返回其它错误，调用方按 500 拒绝）。
	GetValid(ctx context.Context, sid string) (*Session, error)
	// ListActiveByUser 列出账号的有效会话（未吊销、未过期、未空闲超时，与 GetValid 同一条件），按 last_used_at、id
	// 升序。会话策略用，调用方已在登录事务里锁住用户行。
	ListActiveByUser(ctx context.Context, userID string) ([]*Session, error)
	// RevokeReplaced 吊销该账号的这些会话并标记为被新登录顶掉；不属于该账号或已吊销的 ID 不受影响。
	RevokeReplaced(ctx context.Context, userID string, ids []string) error
	GetByFamily(ctx context.Context, family string) (*Session, error)
	// Get 按 sid 查原始行（不校验有效性），用于踢下线时的归属检查。本仓库的方法查不到会话时一律返回
	// ErrSessionNotFound（不是表示用户不存在的 ErrNotFound）。
	Get(ctx context.Context, sid string) (*Session, error)
	// UpdateAuthTime 是成功的重新验证：更新 auth_time 并把本次验证方式追加进 amr。
	UpdateAuthTime(ctx context.Context, sid string, authTime time.Time, method string) error
	// TryRotateRefresh 是刷新时的条件 UPDATE：命中的话更新为新一代 token 并返回会话；
	// 未命中返回 (nil, nil)。竞态敏感的判断全在这条 SQL 里。
	TryRotateRefresh(ctx context.Context, family, presentedHash, newHash string, grace, idleTimeout time.Duration, now time.Time) (*Session, error)
	Revoke(ctx context.Context, sid string) error
	RevokeAllByUser(ctx context.Context, userID string) error
	// RevokeByLoginIdentity 吊销用该登录方式建立的会话（换绑/解绑时用）；
	// exceptSID（当前会话）除外。
	RevokeByLoginIdentity(ctx context.Context, identityID, exceptSID string) error
	// RepointLoginIdentity 把当前会话的 login_identity_id 改指向换绑后的新登录方式。
	RepointLoginIdentity(ctx context.Context, sid, identityID string) error
	// ClearLoginIdentity 解除当前会话与被删登录方式的关联（解绑的最后清理）。
	ClearLoginIdentity(ctx context.Context, sid, identityID string) error
	ListByUser(ctx context.Context, userID string) ([]*Session, error)
	// PageByUser 只列有效会话（与 GetValid 同一条件，不看账号状态），按 created_at、id 倒序分页；cursor 规则同
	// IdentityRepository.PageByUser。
	PageByUser(ctx context.Context, userID, cursor string, limit int) (items []*Session, nextCursor string, err error)
	// PurgeExpired 物理删除已过期、以及吊销超过 revokedGrace 的行，返回删除数量。
	PurgeExpired(ctx context.Context, now time.Time, revokedGrace time.Duration) (int64, error)
}

// OAuthStateRepository 管 oauth_states 表。
type OAuthStateRepository interface {
	Create(ctx context.Context, v *OAuthState) error
	// Take 一次性读取：DELETE ... WHERE id_hash = $1 AND expires_at > now() RETURNING。
	// 不存在或已过期返回 ErrNotFound。
	Take(ctx context.Context, idHash string) (*OAuthState, error)
	PurgeExpired(ctx context.Context, now time.Time) (int64, error)
}

// VerificationCodeRepository 管 verification_codes 表。同一个 CodeChallenge 只有最新一行有效。
type VerificationCodeRepository interface {
	// Lock 在当前事务里串行化同一个 challenge 的发码，锁持续到事务结束。只能在事务里调用。
	Lock(ctx context.Context, c CodeChallenge) error
	// ResendAfter 返回 challenge 最新一行距离发出满 interval 还差多久；没有码或已经满了返回 0。
	ResendAfter(ctx context.Context, c CodeChallenge, interval time.Duration) (time.Duration, error)
	// Replace 让 challenge 下未消费的旧码立即过期，再写入新码（ttl 后过期），回填 CreatedAt、ExpiresAt。调用方必须在
	// 同一个事务里先 Lock，否则并发发码可能留下两条有效码。
	Replace(ctx context.Context, v *VerificationCode, ttl time.Duration) error
	// ConsumeLatest 对 challenge 的最新一行原子地提交一次：它未消费、未过期且 attempts < maxAttempts 时 attempts 加一，
	// codeHMAC 一致时同时标记已消费并返回 true；其它情况返回 false。最新一行失效时不回退到更旧的码。
	ConsumeLatest(ctx context.Context, c CodeChallenge, codeHMAC string, maxAttempts int) (bool, error)
	// PurgeExpired 物理删除已过期的行，返回删除数量。
	PurgeExpired(ctx context.Context, now time.Time) (int64, error)
}

// VerificationCounterRepository 管 verification_counters 表：会产生短信费的发码配额，多实例共享、严格计数。
type VerificationCounterRepository interface {
	// Allow 给 key 在 [windowStart, windowStart+window) 这个窗口的计数加一；加之前已达 limit 时不加、返回 false。
	// 和发码在同一个事务里调用，事务回滚时计数一起回滚。
	Allow(ctx context.Context, key string, windowStart time.Time, window time.Duration, limit int64) (bool, error)
	// PurgeExpired 物理删除窗口已结束的行，返回删除数量。
	PurgeExpired(ctx context.Context, now time.Time) (int64, error)
}

// CodeSender 把验证码发给用户（短信等），由 user 模块按配置装配（目前是阿里云短信，见 internal/platform/sms/）。
// 在数据库事务之外调用；返回错误时码可能已经发出，调用方不重试也不回滚配额。实现不能记录 msg.Code。
type CodeSender interface {
	SendCode(ctx context.Context, msg CodeMessage) error
}

// CaptchaVerifier 校验人机验证凭证，和 CodeSender 一起登记。valid=false、err=nil 是凭证没通过；err 非 nil 是供应商
// 不可用。两种情况都不发码。
type CaptchaVerifier interface {
	Verify(ctx context.Context, token, ip string) (valid bool, err error)
}

// Publisher 发布账号级事件；实现用 queue.Inserter，必须和账号写操作在同一事务里调用。
type Publisher interface {
	PublishUserDeleted(ctx context.Context, evt events.UserDeleted) error
}

// AccessTokenIssuer 签发前台用户 access token；实现是 platform/crypto 的 TokenIssuer。
// domain 不依赖 JWT 库，签名密钥不进 domain。
type AccessTokenIssuer interface {
	Issue(userID, sid string, expiresAt time.Time) (string, error)
}

// Deps 是 Service 的全部依赖，由 module.go 组装。
type Deps struct {
	Users      Repository
	Identities IdentityRepository
	OpenIDs    WeChatOpenIDRepository
	Sessions   SessionRepository
	States     OAuthStateRepository
	Codes      VerificationCodeRepository
	Counters   VerificationCounterRepository
	Publisher  Publisher
	Issuer     AccessTokenIssuer
	UoW        uow.UnitOfWork
	Logger     *slog.Logger
	Config     Config
	// SessionPolicy 为 nil 时登录不顶掉任何会话。
	SessionPolicy SessionPolicy
}

// Config 是登录与会话的可调参数，来自 user.Config（module.go 转换）。
type Config struct {
	SessionMaxAge      time.Duration
	SessionIdleTimeout time.Duration
	AccessTokenTTL     time.Duration
	RefreshGracePeriod time.Duration
	ReauthWindow       time.Duration
}
