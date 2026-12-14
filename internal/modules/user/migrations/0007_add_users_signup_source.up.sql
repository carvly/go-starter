SET lock_timeout = '5s';

-- 已有账号由默认值回填为 direct：之前的登录接口都不接收来源。默认值同时让发布窗口里还没升级的实例照常建号；
-- 新代码建号时一律显式写入。
ALTER TABLE users ADD COLUMN signup_source TEXT NOT NULL DEFAULT 'direct';

COMMENT ON COLUMN users.signup_source IS '注册来源：建号时客户端声明、且服务端登记过的获客渠道，没有或不认得时是 direct；客户端可以伪造，只用于统计';

RESET lock_timeout;
