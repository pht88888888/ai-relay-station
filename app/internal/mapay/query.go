package mapay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	queryURL = "https://pay.mapay.cn/xpay/epay/api.php"
	maxReply = 32 << 10
)

// ErrUnpaid indicates an explicit unpaid response, not a transport failure.
var ErrUnpaid = errors.New("mapay: order unpaid")

var errQuery = errors.New("mapay: order query failed")

func directTransport() *http.Transport {
	// Never inherit ProxyFromEnvironment, DefaultTransport or its middleware.
	return &http.Transport{
		DialContext:            (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
		TLSHandshakeTimeout:    3 * time.Second,
		ResponseHeaderTimeout:  5 * time.Second,
		MaxResponseHeaderBytes: 32 << 10,
		DisableCompression:     true,
		DisableKeepAlives:      true,
	}
}

// Query returns nil error only for a paid order. The caller must compare
// method and amount against local state, including when handling ErrUnpaid.
func (c *Client) Query(ctx context.Context, order string) (Receipt, error) {
	if !orderPattern.MatchString(order) || ctx == nil || ctx.Err() != nil {
		return Receipt{}, errQuery
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	params := url.Values{
		"act":          {"order"},
		"pid":          {c.pid},
		"key":          {c.key},
		"out_trade_no": {order},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, queryURL+"?"+params.Encode(), nil)
	if err != nil {
		return Receipt{}, errQuery
	}
	// RoundTrip makes exactly one request, never following Location. The URL
	// contains the secret; never wrap transport, gateway or decoder errors.
	resp, err := c.transport.RoundTrip(req)
	if err != nil || resp == nil || resp.Body == nil {
		return Receipt{}, errQuery
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength > maxReply {
		return Receipt{}, errQuery
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReply+1))
	if err != nil || len(body) > maxReply || ctx.Err() != nil {
		return Receipt{}, errQuery
	}
	return c.decodeReply(body, order)
}

// Reject duplicate fields (including escaped aliases) instead of accepting
// encoding/json's default last-value-wins behavior. Ignore gateway metadata.
func (c *Client) decodeReply(body []byte, order string) (Receipt, error) {
	if !utf8.Valid(body) {
		return Receipt{}, errQuery
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return Receipt{}, errQuery
	}
	fields := make(map[string]string)
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return Receipt{}, errQuery
		}
		lower := strings.ToLower(key)
		if _, exists := fields[lower]; exists {
			return Receipt{}, errQuery
		}
		fields[lower] = ""
		switch lower {
		case "code", "status", "pid", "type", "trade_no", "out_trade_no", "money":
			if key != lower {
				return Receipt{}, errQuery
			}
			value, err := d.Token()
			if err != nil {
				return Receipt{}, errQuery
			}
			switch v := value.(type) {
			case string:
				fields[key] = v
			case json.Number:
				if key == "trade_no" && strings.Trim(v.String(), "0123456789") != "" {
					return Receipt{}, errQuery
				}
				fields[key] = v.String()
			default:
				return Receipt{}, errQuery
			}
		default:
			var extra json.RawMessage
			if d.Decode(&extra) != nil {
				return Receipt{}, errQuery
			}
		}
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') {
		return Receipt{}, errQuery
	}
	if _, err := d.Token(); err != io.EOF {
		return Receipt{}, errQuery
	}
	trade, method := fields["trade_no"], fields["type"]
	cents, ok := parseMoney(fields["money"])
	if !ok || fields["code"] != "1" || fields["pid"] != c.pid || fields["out_trade_no"] != order || !validMethod(method) || (trade != "" && !tradePattern.MatchString(trade)) {
		return Receipt{}, errQuery
	}
	receipt := Receipt{Order: order, Method: method, Trade: trade, Cents: cents}
	if fields["status"] == "0" {
		return receipt, ErrUnpaid
	}
	if fields["status"] != "1" || trade == "" {
		return Receipt{}, errQuery
	}
	return receipt, nil
}
