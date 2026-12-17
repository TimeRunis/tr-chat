package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/TimeRunis/tr-chat/server/internal/auth"
	"github.com/TimeRunis/tr-chat/server/internal/core"
	"github.com/TimeRunis/tr-chat/server/internal/group"
	"github.com/TimeRunis/tr-chat/server/internal/media"
	"github.com/TimeRunis/tr-chat/server/internal/message"
	"github.com/TimeRunis/tr-chat/server/internal/storage"
	"github.com/TimeRunis/tr-chat/server/internal/store"
)

func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func success(w http.ResponseWriter, v any) {
	respond(w, 200, map[string]any{"data": v, "requestId": w.Header().Get("X-Request-ID")})
}

func problem(w http.ResponseWriter, status int, code, msg string) {
	respond(w, status, map[string]string{"code": code, "message": msg, "requestId": w.Header().Get("X-Request-ID")})
}

func failure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, core.ErrInvalid):
		problem(w, 400, "INVALID_REQUEST", "参数不正确")
	case errors.Is(err, auth.ErrRegistrationClosed):
		problem(w, 403, "REGISTRATION_CLOSED", "当前未开放注册")
	case errors.Is(err, auth.ErrInviteRequired):
		problem(w, 400, "INVITE_REQUIRED", "请输入邀请码")
	case errors.Is(err, auth.ErrInviteDigest):
		problem(w, 400, "INVITE_FORMAT", "请填写创建时 CODE= 后的 26 位邀请码，不能使用 64 位摘要")
	case errors.Is(err, auth.ErrInvalidInvite):
		problem(w, 403, "INVITE_INVALID", "邀请码无效或已失效")
	case errors.Is(err, auth.ErrDuplicate):
		problem(w, 409, "ACCOUNT_EXISTS", "账号已被使用")
	case errors.Is(err, auth.ErrLogin):
		problem(w, 401, "INVALID_CREDENTIALS", "账号或密码错误")
	case errors.Is(err, auth.ErrExpired):
		problem(w, 401, "SESSION_EXPIRED", "请重新登录")
	case errors.Is(err, core.ErrMember):
		problem(w, 403, "MEMBERSHIP_INVALID", "会话成员身份无效")
	case errors.Is(err, core.ErrReadOnly):
		problem(w, 403, "CONVERSATION_READ_ONLY", "私聊已转为只读，重新添加好友后才能继续聊天")
	case errors.Is(err, group.ErrForbidden):
		problem(w, 403, "GROUP_FORBIDDEN", "没有该群管理权限")
	case errors.Is(err, core.ErrNotFound):
		problem(w, 404, "NOT_FOUND", "资源不可见")
	case errors.Is(err, media.ErrQuota):
		problem(w, 413, "FILE_QUOTA", "附件总量超出用户配额")
	case errors.Is(err, media.ErrTooLarge):
		problem(w, 413, "FILE_TOO_LARGE", "附件过大")
	case errors.Is(err, media.ErrOffset):
		problem(w, 409, "UPLOAD_OFFSET_MISMATCH", "请用原上传编号重新获取已确认的偏移量")
	case errors.Is(err, storage.ErrPending):
		w.Header().Set("Retry-After", "2")
		problem(w, 409, "UPLOAD_PENDING", "文件或图片尺寸尚未就绪，请稍后重新确认")
	case errors.Is(err, media.ErrFileInvalid):
		problem(w, 410, "FILE_INVALID", "附件已失效")
	case errors.Is(err, media.ErrStickerLimit):
		problem(w, 409, "STICKER_LIMIT", "收藏的表情数量已达上限")
	case errors.Is(err, media.ErrStickerSize):
		problem(w, 413, "STICKER_TOO_LARGE", "图片超过单个表情大小限制")
	case errors.Is(err, media.ErrStickerFormat):
		problem(w, 415, "STICKER_FORMAT", "不支持的表情图片格式")
	case errors.Is(err, media.ErrStorage):
		problem(w, 503, "STORAGE_UNAVAILABLE", "附件存储暂时不可用")
	case errors.Is(err, message.ErrFile):
		problem(w, 409, "FILE_STATE_CONFLICT", "文件不可绑定、已过期或已使用")
	case errors.Is(err, message.ErrForbidden):
		problem(w, 403, "MESSAGE_FORBIDDEN", "无权修改这条消息")
	case errors.Is(err, message.ErrNotEditable):
		problem(w, 409, "MESSAGE_NOT_EDITABLE", "只可编辑未撤回的文本消息")
	case errors.Is(err, message.ErrStale):
		problem(w, 409, "MESSAGE_CHANGED", "消息已更新，请刷新后再编辑")
	case errors.Is(err, core.ErrAlreadyMember):
		problem(w, 409, "ALREADY_MEMBER", "该用户已在群内")
	case errors.Is(err, group.ErrJoinPending):
		problem(w, 409, "JOIN_REQUEST_PENDING", "已有待审批的入群申请")
	case errors.Is(err, group.ErrJoinClosed):
		problem(w, 409, "JOIN_REQUEST_CLOSED", "入群申请已处理或已失效")
	case errors.Is(err, core.ErrInvitation):
		problem(w, 409, "INVITATION_CLOSED", "会话邀请已处理或已失效")
	case errors.Is(err, core.ErrConflict):
		problem(w, 409, "IDEMPOTENCY_CONFLICT", "请求编号已用于其他内容")
	case errors.Is(err, store.ErrBusy), errors.Is(err, context.DeadlineExceeded):
		w.Header().Set("Retry-After", "1")
		problem(w, 503, "SERVICE_BUSY", "请稍后重试")
	default:
		slog.Error("request failed", "requestId", w.Header().Get("X-Request-ID"), "error", err)
		problem(w, 500, "INTERNAL_ERROR", "服务内部错误")
	}
}
