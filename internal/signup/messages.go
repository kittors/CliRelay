package signup

import (
	"fmt"
	"html"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/mailer"
)

// wording is the text of the three mails in one language. %s is the name the
// operator gave the sender.
type wording struct {
	codeSubject string // code, name
	codeTitle   string
	codeLead    string // name
	codeNote    string // minutes
	ignore      string

	takenSubject string // name
	takenTitle   string
	takenLead    string // name
	takenNote    string

	testSubject string // name
	testTitle   string
	testLead    string
}

var wordings = map[string]wording{
	"zh": {
		codeSubject: "%s 是你的 %s 验证码", codeTitle: "你的验证码", codeLead: "在注册页面填入这 6 位数字，就能继续注册 %s。",
		codeNote: "%d 分钟内有效。请不要把它告诉任何人，我们也不会向你索要。", ignore: "如果不是你本人操作，忽略这封邮件即可，不会有任何账号被创建。",
		takenSubject: "你已经有 %s 账号了", takenTitle: "这个邮箱已经注册过", takenLead: "刚才有人用这个邮箱注册 %s，但它名下已经有账号了，所以没有新建。",
		takenNote:   "直接用这个邮箱和原来的密码登录就行。忘了密码请联系管理员重置。",
		testSubject: "%s 发信测试", testTitle: "发信已经可用", testLead: "收到这封邮件，说明注册验证码能正常送达。",
	},
	"en": {
		codeSubject: "%s is your %s verification code", codeTitle: "Your verification code", codeLead: "Enter these 6 digits on the sign-up page to continue with %s.",
		codeNote: "It works for %d minutes. Never share it with anyone; we will never ask you for it.", ignore: "If this was not you, ignore this email. No account has been created.",
		takenSubject: "You already have a %s account", takenTitle: "This email is already registered", takenLead: "Someone just tried to sign up for %s with this email. It already has an account, so nothing new was created.",
		takenNote:   "Sign in with this email and your existing password. If you forgot it, ask your administrator to reset it.",
		testSubject: "%s email test", testTitle: "Email delivery works", testLead: "You received this message, so sign-up codes will arrive too.",
	},
	"ru": {
		codeSubject: "%s — ваш код подтверждения %s", codeTitle: "Ваш код подтверждения", codeLead: "Введите эти 6 цифр на странице регистрации, чтобы продолжить регистрацию в %s.",
		codeNote: "Код действует %d минут. Никому его не сообщайте: мы никогда не просим его назвать.", ignore: "Если это были не вы, просто проигнорируйте письмо. Аккаунт не создан.",
		takenSubject: "У вас уже есть аккаунт %s", takenTitle: "Эта почта уже зарегистрирована", takenLead: "Кто-то попытался зарегистрироваться в %s с этим адресом. Аккаунт с ним уже существует, поэтому новый не создан.",
		takenNote:   "Войдите с этим адресом и прежним паролем. Если вы его забыли, попросите администратора сбросить пароль.",
		testSubject: "Проверка почты %s", testTitle: "Отправка почты работает", testLead: "Вы получили это письмо, значит коды регистрации тоже будут приходить.",
	},
}

// defaultSenderName is used while the operator gave none.
const defaultSenderName = "CliRelay"

func wordingFor(locale string) (wording, string) {
	language, _, _ := strings.Cut(strings.ToLower(strings.ReplaceAll(strings.TrimSpace(locale), "_", "-")), "-")
	if text, ok := wordings[language]; ok {
		return text, language
	}
	return wordings["en"], "en"
}

func senderName(name string) string {
	if name = strings.TrimSpace(name); name == "" {
		return defaultSenderName
	}
	return name
}

func codeMail(to, name, locale, code string) mailer.Message {
	text, language := wordingFor(locale)
	name = senderName(name)
	return compose(to, language, fmt.Sprintf(text.codeSubject, code, name), text.codeTitle, code,
		fmt.Sprintf(text.codeLead, name), fmt.Sprintf(text.codeNote, int(CodeLifetime.Minutes())), text.ignore)
}

func takenMail(to, name, locale string) mailer.Message {
	text, language := wordingFor(locale)
	name = senderName(name)
	return compose(to, language, fmt.Sprintf(text.takenSubject, name), text.takenTitle, "", fmt.Sprintf(text.takenLead, name), text.takenNote)
}

func testMail(to, name, locale string) mailer.Message {
	text, language := wordingFor(locale)
	return compose(to, language, fmt.Sprintf(text.testSubject, senderName(name)), text.testTitle, "", text.testLead)
}

// compose lays a mail out. Everything is inline and nothing is fetched: mail
// clients drop style sheets, and a remote picture would report who opened it.
func compose(to, language, subject, title, code string, paragraphs ...string) mailer.Message {
	var plain, rich strings.Builder
	plain.WriteString(title + "\n\n")
	fmt.Fprintf(&rich, `<!doctype html><html lang=%q><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"><meta name="color-scheme" content="light dark"></head>`, language)
	rich.WriteString(`<body style="margin:0;padding:32px 16px;background:#eef3fb;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI','PingFang SC','Microsoft YaHei',Arial,sans-serif">`)
	rich.WriteString(`<table role="presentation" width="100%" cellspacing="0" cellpadding="0"><tr><td align="center"><table role="presentation" width="100%" cellspacing="0" cellpadding="0" style="max-width:440px;background:#ffffff;border-radius:20px"><tr><td style="padding:36px 32px">`)
	fmt.Fprintf(&rich, `<h1 style="margin:0 0 12px;font-size:22px;line-height:30px;color:#0d1a38">%s</h1>`, html.EscapeString(title))
	paragraph := func(value string, muted bool) {
		color := "#33415f"
		if muted {
			color = "#6b7894"
		}
		fmt.Fprintf(&rich, `<p style="margin:0 0 12px;font-size:15px;line-height:24px;color:%s">%s</p>`, color, html.EscapeString(value))
		plain.WriteString(value + "\n\n")
	}
	for i, value := range paragraphs {
		paragraph(value, i > 0)
		if i == 0 && code != "" {
			// One run of digits: copying it must not bring spaces along.
			fmt.Fprintf(&rich, `<p style="margin:20px 0;padding:18px 0;border-radius:14px;background:#e6f0ff;text-align:center;font-size:34px;line-height:40px;font-weight:700;letter-spacing:8px;color:#0b4fd6;font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace">%s</p>`, html.EscapeString(code))
			plain.WriteString(code + "\n\n")
		}
	}
	rich.WriteString(`</td></tr></table></td></tr></table></body></html>`)
	return mailer.Message{To: to, Subject: subject, Text: strings.TrimSpace(plain.String()) + "\n", HTML: rich.String()}
}
