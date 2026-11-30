package auth

import (
	"fmt"
	"strings"
)

// 业务通知邮件（非验证码类）。
//
// 与验证码邮件的区别：不写 EmailVerificationCode 表、不限速、不做域名白名单校验
// —— 收件人是注册用户自己的邮箱（或申请时填写的联系邮箱），不是外部任意地址。
// 邮件发送失败不阻断主流程：审核结果已经落库 + 站内信已写，邮件只是补充触达。

// SendNotificationEmail 发送一封业务通知邮件。
// 邮件服务未配置时返回 (false, nil)：调用方据此跳过，不视为错误。
func (s *Service) SendNotificationEmail(recipient string, subject string, body string) (bool, error) {
	recipient = NormalizeEmail(recipient)
	if recipient == "" {
		return false, nil
	}
	if err := ValidateEmail(recipient); err != nil {
		return false, nil // 联系邮箱格式非法：静默跳过，不阻断审核
	}
	enabled, err := s.EmailEnabled()
	if err != nil {
		return false, err
	}
	if !enabled {
		return false, nil
	}
	settingRow, value, err := s.readEmailSetting()
	if err != nil {
		return false, err
	}
	_ = settingRow
	value = resolveEmailSender(value, s.host.BrandName())
	if err := s.deliverEmail(value, EmailDelivery{Purpose: "notification", Recipient: recipient, Mail: OutgoingMail{Subject: subject, Text: body}}); err != nil {
		return false, fmt.Errorf("发送通知邮件：%w", err)
	}
	return true, nil
}

// AgentApprovedEmailBody 代理审核通过邮件正文。
func AgentApprovedEmailBody(brandName string, applicantName string, domain string, vipBps int64) string {
	var b strings.Builder
	b.WriteString("你好，" + applicantName + "：\n\n")
	b.WriteString("你的" + brandName + "代理商申请已审核通过。\n\n")
	if domain != "" {
		b.WriteString("你的专属站点：https://" + domain + "\n")
	}
	b.WriteString(fmt.Sprintf("你的代理折扣：%.2f 折（对外售价按标准价的 %d%% 计算）\n", float64(vipBps)/1000, vipBps/100))
	b.WriteString("\n登录后可在「代理中心」查看你的专属域名、客户与收益。\n")
	b.WriteString("\n如果这不是你本人的操作，请忽略本邮件。")
	return b.String()
}

// AgentRejectedEmailBody 代理审核拒绝邮件正文。
func AgentRejectedEmailBody(brandName string, applicantName string, reason string) string {
	var b strings.Builder
	b.WriteString("你好，" + applicantName + "：\n\n")
	b.WriteString("很抱歉，你的" + brandName + "代理商申请未通过审核。\n\n")
	if reason != "" {
		b.WriteString("原因：" + reason + "\n\n")
	}
	b.WriteString("你可以调整后重新提交申请。\n")
	return b.String()
}
