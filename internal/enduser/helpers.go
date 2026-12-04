package enduser

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/identity"
)

const keyAlphabet = "abcdefghijklmnopqrstuvwxyz0123456789"

func NormalizeUsername(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return hex.EncodeToString(sum[:])
}

func randomPrefixedToken(prefix string) (plain, hash string, err error) {
	raw := make([]byte, 32)
	if _, err = rand.Read(raw); err != nil {
		return "", "", err
	}
	plain = prefix + base64.RawURLEncoding.EncodeToString(raw)
	return plain, tokenHash(plain), nil
}

func GenerateAPIKey() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("sk-")
	for _, v := range raw {
		b.WriteByte(keyAlphabet[int(v)%len(keyAlphabet)])
	}
	return b.String(), nil
}

func MaskAPIKey(key string) string {
	key = strings.TrimSpace(key)
	if len(key) <= 10 {
		return key
	}
	return key[:5] + strings.Repeat("•", 16) + key[len(key)-3:]
}

// UsernameFromDisplay builds a login username from a display name / key name.
// Han characters map through a small common-surname/name table to pinyin; remaining
// non-ASCII becomes a short stable hash segment. Collisions get numeric suffixes by caller.
func UsernameFromDisplay(display string) string {
	display = strings.TrimSpace(display)
	if display == "" {
		return randomUserSlug()
	}
	var b strings.Builder
	for _, r := range strings.ToLower(display) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '_' || r == '.':
			b.WriteByte('_')
		default:
			if py, ok := hanPinyin[r]; ok {
				b.WriteString(py)
			} else if r > unicode.MaxASCII {
				// stable fragment for unmapped han / symbols
				sum := sha256.Sum256([]byte(string(r)))
				b.WriteString(hex.EncodeToString(sum[:2]))
			}
		}
	}
	out := strings.Trim(b.String(), "_")
	for strings.Contains(out, "__") {
		out = strings.ReplaceAll(out, "__", "_")
	}
	if out == "" {
		sum := sha256.Sum256([]byte(display))
		return "u_" + hex.EncodeToString(sum[:6])
	}
	if len(out) > 48 {
		out = out[:48]
	}
	return out
}

// Common Chinese surname/given-name syllables used in existing key display names.
// Enough for migration nicknames without a full pinyin dictionary dependency.
var hanPinyin = map[rune]string{
	'陈': "chen", '龙': "long", '袁': "yuan", '蔚': "wei", '唐': "tang", '承': "cheng",
	'震': "zhen", '张': "zhang", '军': "jun", '宝': "bao", '郭': "guo", '学': "xue",
	'书': "shu", '吴': "wu", '俊': "jun", '杰': "jie", '方': "fang", '勇': "yong",
	'石': "shi", '雷': "lei", '波': "bo", '韩': "han", '飞': "fei", '胡': "hu",
	'才': "cai", '亮': "liang", '王': "wang", '李': "li", '刘': "liu", '赵': "zhao",
	'黄': "huang", '周': "zhou", '徐': "xu", '孙': "sun", '马': "ma", '朱': "zhu",
	'林': "lin", '何': "he", '高': "gao", '梁': "liang", '郑': "zheng", '罗': "luo",
	'宋': "song", '谢': "xie", '曹': "cao", '许': "xu", '邓': "deng", '萧': "xiao",
	'冯': "feng", '曾': "zeng", '程': "cheng", '蔡': "cai", '彭': "peng", '潘': "pan",
	'于': "yu", '董': "dong", '余': "yu", '苏': "su", '叶': "ye", '吕': "lv",
	'魏': "wei", '蒋': "jiang", '田': "tian", '杜': "du", '丁': "ding", '沈': "shen",
	'姜': "jiang", '范': "fan", '江': "jiang", '傅': "fu", '钟': "zhong", '卢': "lu",
	'汪': "wang", '戴': "dai", '崔': "cui", '任': "ren", '陆': "lu", '廖': "liao",
	'姚': "yao", '金': "jin", '邱': "qiu", '夏': "xia", '谭': "tan", '韦': "wei",
	'贾': "jia", '邹': "zou", '熊': "xiong", '孟': "meng", '秦': "qin", '阎': "yan",
	'薛': "xue", '侯': "hou", '白': "bai", '段': "duan", '郝': "hao", '孔': "kong",
	'邵': "shao", '史': "shi", '毛': "mao", '常': "chang", '万': "wan", '顾': "gu",
	'赖': "lai", '武': "wu", '康': "kang", '贺': "he", '严': "yan", '尹': "yin",
	'钱': "qian", '施': "shi", '牛': "niu", '洪': "hong", '龚': "gong", '伟': "wei",
	'强': "qiang", '敏': "min", '静': "jing", '丽': "li", '娜': "na", '芳': "fang",
	'燕': "yan", '红': "hong", '华': "hua", '明': "ming", '平': "ping", '刚': "gang",
	'超': "chao", '辉': "hui", '鹏': "peng", '涛': "tao", '浩': "hao", '宇': "yu",
	'轩': "xuan", '博': "bo", '文': "wen", '斌': "bin", '洋': "yang", '鑫': "xin",
	'磊': "lei", '峰': "feng", '凯': "kai", '健': "jian", '建': "jian", '国': "guo",
	'东': "dong", '海': "hai", '云': "yun", '成': "cheng", '志': "zhi", '永': "yong",
	'新': "xin", '生': "sheng", '兵': "bing",
}

func randomUserSlug() string {
	raw := make([]byte, 4)
	_, _ = rand.Read(raw)
	return "user_" + hex.EncodeToString(raw)
}

func ensureActorTenantScope(actor identity.Principal, tenantID string) error {
	if actor.PlatformAdmin || tenantID == actor.EffectiveTenant.ID {
		return nil
	}
	return ErrTenantScope
}

func requireUUID(id string) error {
	if _, err := uuid.Parse(strings.TrimSpace(id)); err != nil {
		return ErrNotFound
	}
	return nil
}

func scanUser(scanner interface{ Scan(dest ...any) error }) (User, error) {
	var u User
	var lastLogin, lockedUntil sql.NullTime
	var modelsJSON, channelsJSON, groupsJSON, policyJSON string
	err := scanner.Scan(
		&u.ID, &u.TenantID, &u.Username, &u.DisplayName, &u.Status,
		&u.MustChangePassword, &lastLogin, &u.FailedLoginCount, &u.LockStage, &lockedUntil,
		&u.CreatedAt, &u.UpdatedAt, &u.Version,
		&u.PermissionProfileID, &u.DailyLimit, &u.TotalQuota, &u.SpendingLimit, &u.DailySpendingLimit,
		&u.PeriodSpendingLimits.FiveHour, &u.PeriodSpendingLimits.Week, &u.PeriodSpendingLimits.Month, &u.ConcurrencyLimit, &u.RPMLimit, &u.TPMLimit,
		&modelsJSON, &channelsJSON, &groupsJSON, &u.SystemPrompt, &policyJSON,
	)
	if err != nil {
		return u, err
	}
	if lastLogin.Valid {
		t := lastLogin.Time
		u.LastLoginAt = &t
	}
	if lockedUntil.Valid {
		t := lockedUntil.Time
		u.LockedUntil = &t
	}
	u.PeriodSpendingLimits.Day = u.DailySpendingLimit
	u.AllowedModels = decodeJSONStringList(modelsJSON)
	u.AllowedChannels = decodeJSONStringList(channelsJSON)
	u.AllowedChannelGroups = decodeJSONStringList(groupsJSON)
	setUserAccessPolicy(&u, decodeAccountPolicy(u.ID, policyJSON))
	return u, nil
}

func decodeJSONStringList(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "[]" {
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}

func encodeJSONStringList(values []string) string {
	if len(values) == 0 {
		return "[]"
	}
	b, err := json.Marshal(values)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func clampNonNegInt(v int) int {
	if v < 0 {
		return 0
	}
	return v
}

func clampNonNegFloat(v float64) float64 {
	if v < 0 {
		return 0
	}
	return v
}
