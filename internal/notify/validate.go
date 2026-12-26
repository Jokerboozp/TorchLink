package notify

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
)

func parseHHMM(v string) (int, bool) {
	v = strings.TrimSpace(v)
	if len(v) != 5 || v[2] != ':' {
		return 0, false
	}
	h, err1 := strconv.Atoi(v[:2])
	m, err2 := strconv.Atoi(v[3:])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

var (
	idPattern     = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	emailPattern  = regexp.MustCompile(`^[^@\s]{1,64}@[^@\s]{1,190}\.[^@\s]{2,}$`)
	mobilePattern = regexp.MustCompile(`^\+?[0-9][0-9-]{5,19}$`)
)

const (
	maxStages     = 8
	maxStageDelay = 24 * 60 * 60
	maxListItems  = 100
)

// ValidChannelType reports whether the type is supported.
func ValidChannelType(kind string) bool {
	switch kind {
	case ChannelSMTP, ChannelWeCom, ChannelDingTalk, ChannelFeishu, ChannelWebhook, ChannelSMS, ChannelVoice:
		return true
	}
	return false
}

// ValidatePolicy checks a policy against the tenant's channels.
func ValidatePolicy(p Policy, channels map[string]Channel) error {
	if !idPattern.MatchString(p.ID) {
		return errors.New("策略标识须为 1 至 64 位字母、数字、点、横线或下划线")
	}
	if name := strings.TrimSpace(p.Name); name == "" || len([]rune(name)) > 64 {
		return errors.New("请填写不超过 64 个字的策略名称")
	}
	if len(p.Stages) == 0 || len(p.Stages) > maxStages {
		return errors.New("通知策略须包含 1 至 8 级通知")
	}
	if len(p.Levels) > maxListItems || len(p.AlarmTypes) > maxListItems || len(p.ProductIDs) > maxListItems {
		return errors.New("筛选条件过多")
	}
	if strings.TrimSpace(p.QuietStart) != "" || strings.TrimSpace(p.QuietEnd) != "" {
		if _, ok := parseHHMM(p.QuietStart); !ok {
			return errors.New("免打扰开始时间格式须为 HH:MM")
		}
		if _, ok := parseHHMM(p.QuietEnd); !ok {
			return errors.New("免打扰结束时间格式须为 HH:MM")
		}
	}
	previous := -1
	for i, stage := range p.Stages {
		if i == 0 && stage.DelaySeconds != 0 {
			return errors.New("第 1 级通知须立即发送")
		}
		if stage.DelaySeconds <= previous || stage.DelaySeconds > maxStageDelay {
			return errors.New("升级等待时间须逐级递增且不超过 24 小时")
		}
		previous = stage.DelaySeconds
		if len(stage.ChannelIDs) == 0 {
			return errors.New("每级通知至少选择一个通知渠道")
		}
		for _, id := range stage.ChannelIDs {
			if _, ok := channels[id]; !ok {
				return errors.New("通知渠道不存在")
			}
		}
		if len(stage.Users)+len(stage.Roles)+len(stage.Emails)+len(stage.Mobiles) > maxListItems {
			return errors.New("接收人过多")
		}
		for _, v := range stage.Emails {
			if !emailPattern.MatchString(v) {
				return errors.New("邮箱格式无效：" + v)
			}
		}
		for _, v := range stage.Mobiles {
			if !mobilePattern.MatchString(v) {
				return errors.New("手机号格式无效：" + v)
			}
		}
	}
	return nil
}

// ValidateChannel checks the channel fields saved by administrators.
func ValidateChannel(c Channel) error {
	if !idPattern.MatchString(c.ID) {
		return errors.New("渠道标识须为 1 至 64 位字母、数字、点、横线或下划线")
	}
	if name := strings.TrimSpace(c.Name); name == "" || len([]rune(name)) > 64 {
		return errors.New("请填写不超过 64 个字的渠道名称")
	}
	if !ValidChannelType(c.Type) {
		return errors.New("不支持的通知渠道类型")
	}
	if c.Type == ChannelSMTP && !emailPattern.MatchString(c.Config.From) {
		return errors.New("发件人邮箱格式无效")
	}
	if c.Type == ChannelSMS || c.Type == ChannelVoice {
		if m := strings.ToUpper(strings.TrimSpace(c.Config.Method)); m != "" && m != "POST" && m != "PUT" && m != "GET" {
			return errors.New("短信/语音网关请求方法仅支持 POST、PUT 或 GET")
		}
		if len([]rune(c.Config.BodyTemplate)) > 4000 {
			return errors.New("请求体模板不超过 4000 字符")
		}
		if strings.ContainsAny(c.Config.AuthHeader, "\r\n:") || strings.ContainsAny(c.Config.ContentType, "\r\n") {
			return errors.New("请求头或 Content-Type 格式无效")
		}
	}
	return nil
}

// ReferencedBy lists the policies that use a channel.
func ReferencedBy(policies []Policy, channelID string) []string {
	out := []string{}
	for _, p := range policies {
		for _, stage := range p.Stages {
			if containsString(stage.ChannelIDs, channelID) {
				out = append(out, p.Name)
				break
			}
		}
	}
	return out
}

func containsString(list []string, v string) bool {
	for _, item := range list {
		if item == v {
			return true
		}
	}
	return false
}
