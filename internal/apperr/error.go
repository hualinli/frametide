// Package apperr describes errors that are safe to expose to clients.
// Messages are fixed public text. Wrap errors with %w to add private context.
package apperr

type Error struct {
	Code    int
	Message string
}

func (e *Error) Error() string { return e.Message }

var (
	Internal         = &Error{10000, "服务器内部错误，请稍后重试。"}
	InvalidJSON      = &Error{10001, "请求内容格式不正确。"}
	ExpectedJSON     = &Error{10002, "请使用 application/json 提交请求。"}
	Busy             = &Error{10003, "请求过于频繁，请稍后重试。"}
	Unavailable      = &Error{10004, "服务暂时不可用，请稍后重试。"}
	NotFound         = &Error{10005, "请求的资源不存在。"}
	MethodNotAllowed = &Error{10006, "请求方法不支持。"}
	Timeout          = &Error{10007, "请求超时，请稍后重试。"}

	InvalidUsername    = &Error{11001, "用户名需为 1–32 个字母、数字或下划线，支持中文。"}
	InvalidPassword    = &Error{11002, "密码需为 8–128 个字符，不能全是空白。"}
	UsernameTaken      = &Error{11003, "这个用户名已被使用，请换一个。"}
	MissingCredentials = &Error{11004, "请输入用户名和密码。"}
	InvalidCredentials = &Error{11005, "用户名或密码不正确，请重试。"}
	InvalidSession     = &Error{11006, "登录已过期，请重新登录。"}

	Quota          = &Error{12005, "同时上传最多 5 个视频，含上传预留的草稿上限为 20 个。"}
	VideoInvalid   = &Error{13001, "请检查标题、简介及请求参数。"}
	VideoConflict  = &Error{13002, "作品已变化或状态不允许，请刷新后重试。"}
	CoverInvalid   = &Error{13003, "需要有效封面，请重新截帧或上传 5 MB 以内的 JPEG、PNG 或 WebP 图片。"}
	InvalidUpload  = &Error{12001, "请选择不超过 500 MB 的 MP4 文件并提供有效的上传标识。"}
	UploadConflict = &Error{12002, "上传状态已变化，请刷新后再试。"}
	UploadExpired  = &Error{12003, "上传凭证已过期，请重新选择文件。"}
	ObjectMissing  = &Error{12004, "未找到上传文件，请先完成传输。"}
)
