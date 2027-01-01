// Package mapay implements Mapay's classic epay form and notification protocol.
package mapay

import (
	"crypto/md5" // Required by the classic epay wire protocol.
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	SubmitURL = "https://pay.mapay.cn/xpay/epay/submit.php"
	Subject   = "啾灵 API 调用额度"
	maxForm   = 8192
)

var (
	pidPattern   = regexp.MustCompile(`^[0-9]{1,32}$`)
	keyPattern   = regexp.MustCompile(`^[a-zA-Z0-9_-]{16,}$`)
	orderPattern = regexp.MustCompile(`^JL[0-9a-f]{32}$`)
	tradePattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
	labelPattern = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
	moneyPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,16})(\.[0-9]{1,2})?$`)
	errNotify    = errors.New("mapay: invalid notification")
)

type Client struct {
	pid, key, origin string
	transport        http.RoundTripper
}

type Receipt struct {
	Order, Trade, Method string
	Cents                int64
}

func New(pid, key, origin string) (*Client, error) {
	if !pidPattern.MatchString(pid) || !keyPattern.MatchString(key) || !validOrigin(origin) {
		return nil, errors.New("mapay: invalid configuration")
	}
	return &Client{pid: pid, key: key, origin: origin, transport: directTransport()}, nil
}

func validOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.User != nil || origin != "https://"+u.Host || u.Host == "" || strings.Contains(u.Host, "%") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 || port[0] == '0' {
			return false
		}
	}
	host := u.Hostname()
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Is6() == strings.HasPrefix(u.Host, "[")
	}
	if len(host) > 253 || strings.HasPrefix(u.Host, "[") {
		return false
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if !labelPattern.MatchString(label) {
			return false
		}
	}
	// Reject ambiguous browser interpretations of non-canonical IPv4 literals.
	last := labels[len(labels)-1]
	return strings.Trim(last, "0123456789") != "" && !strings.HasPrefix(strings.ToLower(last), "0x")
}

func (c *Client) Merchant() string { return c.pid }

func validMethod(method string) bool { return method == "alipay" || method == "wxpay" }

func (c *Client) sign(v url.Values) string {
	keys := make([]string, 0, len(v))
	for k := range v {
		if k != "sign" && k != "sign_type" && v.Get(k) != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	h := md5.New()
	for i, k := range keys {
		if i > 0 {
			io.WriteString(h, "&")
		}
		io.WriteString(h, k+"="+v.Get(k))
	}
	io.WriteString(h, c.key)
	return hex.EncodeToString(h.Sum(nil))
}

func (c *Client) Form(order, method string, cents int64) (url.Values, error) {
	if !orderPattern.MatchString(order) || !validMethod(method) || cents <= 0 {
		return nil, errors.New("mapay: invalid order")
	}
	v := url.Values{
		"pid":          {c.pid},
		"type":         {method},
		"out_trade_no": {order},
		"notify_url":   {c.origin + "/api/payment/mapay/notify"},
		"return_url":   {c.origin + "/api/payment/mapay/return"},
		"name":         {Subject},
		"money":        {fmt.Sprintf("%d.%02d", cents/100, cents%100)},
		"sign_type":    {"MD5"},
	}
	v.Set("sign", c.sign(v))
	return v, nil
}

// CustomerForm keeps the dedicated owner acceptance callback independent.
func (c *Client) CustomerForm(order, method string, cents int64) (url.Values, error) {
	v, err := c.Form(order, method, cents)
	if err != nil {
		return nil, err
	}
	v.Set("notify_url", c.origin+"/payments/mapay")
	v.Set("return_url", c.origin+"/payments/return")
	v.Set("sign", c.sign(v))
	return v, nil
}

// AcceptanceForm uses a fixed clean return endpoint. No redirect target
// or price can be supplied by the browser.
func (c *Client) AcceptanceForm(order, method string) (url.Values, error) {
	v, err := c.Form(order, method, 100)
	if err != nil {
		return nil, err
	}
	v.Set("return_url", c.origin+"/accept/return")
	v.Set("sign", c.sign(v))
	return v, nil
}

// The gateway can omit trailing zeroes. Never convert through floating point.
func parseMoney(s string) (int64, bool) {
	if !moneyPattern.MatchString(s) {
		return 0, false
	}
	whole, fraction, _ := strings.Cut(s, ".")
	cents, err := strconv.ParseInt(whole+(fraction + "00")[:2], 10, 64)
	return cents, err == nil && cents > 0
}

// Read a single bounded source. Request.Form merges body and query, and
// Request.URL.Query silently ignores decoding errors; neither is safe here.
func notification(r *http.Request) (url.Values, bool) {
	if r == nil || r.URL == nil || len(r.Header.Values("Content-Encoding")) != 0 {
		return nil, false
	}
	raw := r.URL.RawQuery
	switch r.Method {
	case http.MethodGet:
		if len(raw) > maxForm || r.ContentLength != 0 || len(r.TransferEncoding) != 0 || (r.Body != nil && r.Body != http.NoBody) {
			return nil, false
		}
	case http.MethodPost:
		if raw != "" || r.URL.ForceQuery || r.Body == nil || r.ContentLength > maxForm || len(r.Header.Values("Content-Type")) != 1 {
			return nil, false
		}
		media, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/x-www-form-urlencoded" || (len(params) != 0 && (len(params) != 1 || !strings.EqualFold(params["charset"], "utf-8"))) {
			return nil, false
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, maxForm+1))
		if err != nil || len(body) > maxForm || (r.ContentLength >= 0 && int64(len(body)) != r.ContentLength) {
			return nil, false
		}
		raw = string(body)
	default:
		return nil, false
	}
	// Eight required fields; the merchant may omit name, and param is optional.
	if separators := strings.Count(raw, "&"); separators < 7 || separators > 9 {
		return nil, false
	}
	for pair := range strings.SplitSeq(raw, "&") {
		if !strings.Contains(pair, "=") {
			return nil, false
		}
	}
	v, err := url.ParseQuery(raw)
	if err != nil {
		return nil, false
	}
	for k, values := range v {
		if len(values) != 1 {
			return nil, false
		}
		switch k {
		case "pid", "trade_no", "out_trade_no", "type", "name", "money", "trade_status", "sign", "sign_type":
		case "param":
			p := values[0]
			if !utf8.ValidString(p) || strings.ContainsAny(p, "&=\x00\r\n") {
				return nil, false
			}
		default:
			return nil, false
		}
	}
	return v, true
}

// Verify authenticates a success notification. Callers must also match the
// receipt against their local order and settle it idempotently.
func (c *Client) Verify(r *http.Request) (Receipt, error) {
	v, ok := notification(r)
	if !ok || v.Get("pid") != c.pid || v.Get("sign_type") != "MD5" || v.Get("trade_status") != "TRADE_SUCCESS" {
		return Receipt{}, errNotify
	}
	// Verify exactly what was sent. Never drop an unexpected name and retry.
	if v.Has("name") && v.Get("name") != Subject {
		return Receipt{}, errNotify
	}
	order, trade, method := v.Get("out_trade_no"), v.Get("trade_no"), v.Get("type")
	cents, ok := parseMoney(v.Get("money"))
	if !ok || !orderPattern.MatchString(order) || !tradePattern.MatchString(trade) || !validMethod(method) || subtle.ConstantTimeCompare([]byte(v.Get("sign")), []byte(c.sign(v))) != 1 {
		return Receipt{}, errNotify
	}
	return Receipt{Order: order, Trade: trade, Method: method, Cents: cents}, nil
}
