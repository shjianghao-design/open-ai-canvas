package app

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

// 站内信 + 邮件通知。
//
// 为什么不用现有 Announcement：那是全局广播（无 user 过滤），
// 用来发「你的申请通过了」会推给所有用户。因此单独建 user_notifications 表。
//
// 触达策略：站内信是必达的（落库即达），邮件是尽力而为（邮件服务没配、
// 收件箱非法、SMTP 临时故障都不阻断审核主流程，只记日志）。

// UserNotificationPage 用户站内信分页。
func (s *Service) UserNotificationPage(actor *model.User, unreadOnly bool, page int, limit int) ([]model.UserNotification, int64, error) {
	if actor == nil {
		return nil, 0, Unauthorized("请先登录")
	}
	return s.repo.UserNotificationPage(actor.ID, unreadOnly, page, limit)
}

// UserUnreadNotificationCount 未读数。
func (s *Service) UserUnreadNotificationCount(actor *model.User) (int64, error) {
	if actor == nil {
		return 0, Unauthorized("请先登录")
	}
	return s.repo.UserUnreadNotificationCount(actor.ID)
}

// MarkUserNotificationRead 标记单条已读。
func (s *Service) MarkUserNotificationRead(actor *model.User, id string) error {
	if actor == nil {
		return Unauthorized("请先登录")
	}
	if err := s.repo.MarkUserNotificationRead(id, actor.ID); err != nil {
		if errors.Is(err, repository.ErrUserNotificationNotFound) {
			return NotFound("站内信不存在")
		}
		return err
	}
	return nil
}

// MarkAllUserNotificationsRead 全部已读，返回条数。
func (s *Service) MarkAllUserNotificationsRead(actor *model.User) (int64, error) {
	if actor == nil {
		return 0, Unauthorized("请先登录")
	}
	return s.repo.MarkAllUserNotificationsRead(actor.ID)
}

// pushUserNotification 写一条站内信（内部调用，失败只记日志不阻断业务）。
func (s *Service) pushUserNotification(userID string, category string, title string, content string, link string) {
	if userID == "" {
		return
	}
	n := &model.UserNotification{
		UserID:   userID,
		Category: category,
		Title:    title,
		Content:  content,
		Link:     link,
	}
	if err := s.repo.CreateUserNotification(n); err != nil {
		slog.Error("写入站内信失败", "userId", userID, "category", category, "error", err)
	}
}

// sendNotificationMail 尽力而为的邮件通知。
func (s *Service) sendNotificationMail(recipient string, subject string, body string) {
	recipient = strings.TrimSpace(recipient)
	if recipient == "" {
		return
	}
	sent, err := s.authDomain().SendNotificationEmail(recipient, subject, body)
	if err != nil {
		slog.Warn("代理通知邮件发送失败", "recipient", recipient, "error", err)
		return
	}
	if !sent {
		slog.Info("代理通知邮件跳过（邮件服务未配置或收件箱非法）", "recipient", recipient)
	}
}

// notifyAgentApproved 审核通过通知：站内信 + 邮件。
func (s *Service) notifyAgentApproved(ctx context.Context, app *model.MerchantApplication, merchant *model.Merchant, baseDomain string) {
	if app == nil {
		return
	}
	domain := ""
	if app.GrantedSubdomain != "" {
		domain = BuildAgentDomain(app.GrantedSubdomain, baseDomain)
	}
	title := "代理商申请已通过"
	content := "恭喜，你的代理商申请已审核通过。"
	if domain != "" {
		content += "\n专属站点：https://" + domain
	}
	content += "\n代理折扣：八五折（对外售价按标准价的 85% 计算）"
	content += "\n登录后可在「代理中心」查看客户与收益。"
	s.pushUserNotification(app.UserID, "merchant_application", title, content, "/agent")

	brand := s.appearanceBrandName()
	subject := "【" + brand + "】代理商申请已通过"
	body := AgentApprovedEmailBodyForApp(brand, app.ApplicantName, domain, app.GrantedVIPBps)
	s.sendNotificationMail(app.ContactEmail, subject, body)
}

// notifyAgentRejected 审核拒绝通知：站内信 + 邮件。
func (s *Service) notifyAgentRejected(ctx context.Context, app *model.MerchantApplication) {
	if app == nil {
		return
	}
	title := "代理商申请未通过"
	content := "很抱歉，你的代理商申请未通过审核。"
	if app.ReviewNote != "" {
		content += "\n原因：" + app.ReviewNote
	}
	content += "\n你可以调整后重新提交申请。"
	s.pushUserNotification(app.UserID, "merchant_application", title, content, "/agent")

	brand := s.appearanceBrandName()
	subject := "【" + brand + "】代理商申请未通过"
	body := AgentRejectedEmailBodyForApp(brand, app.ApplicantName, app.ReviewNote)
	s.sendNotificationMail(app.ContactEmail, subject, body)
}
