package gb28181

import (
	"bytes"
	"crypto/md5"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"strings"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

// CatalogChannel represents one video channel returned in a GB/T 28181 Catalog MESSAGE.
type CatalogChannel struct {
	DeviceID     string `xml:"DeviceID"`
	Name         string `xml:"Name"`
	Manufacturer string `xml:"Manufacturer"`
	Model        string `xml:"Model"`
	Status       string `xml:"Status"`
	ParentID     string `xml:"ParentID"`
	Parental     string `xml:"Parental"`
}

// MANSCDPEnvelope holds decoded fields from a GB/T 28181 MANSCDP XML message.
type MANSCDPEnvelope struct {
	XMLName    xml.Name         `xml:""`
	CmdType    string           `xml:"CmdType"`
	SN         string           `xml:"SN"`
	DeviceID   string           `xml:"DeviceID"`
	Status     string           `xml:"Status"`
	SumNum     int              `xml:"SumNum"`
	DeviceList []CatalogChannel `xml:"DeviceList>Item"`
}

// DecodeMANSCDP decodes a UTF-8 or GB2312/GBK/GB18030 MANSCDP XML body.
func DecodeMANSCDP(data []byte) (MANSCDPEnvelope, error) {
	var env MANSCDPEnvelope
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.CharsetReader = func(charset string, input io.Reader) (io.Reader, error) {
		switch strings.ToLower(strings.TrimSpace(charset)) {
		case "gb2312", "gbk", "gb18030":
			return transform.NewReader(input, simplifiedchinese.GB18030.NewDecoder()), nil
		default:
			return input, nil
		}
	}
	if err := dec.Decode(&env); err != nil {
		return MANSCDPEnvelope{}, err
	}
	env.CmdType = strings.TrimSpace(env.CmdType)
	env.DeviceID = strings.TrimSpace(env.DeviceID)
	for i := range env.DeviceList {
		env.DeviceList[i].DeviceID = strings.TrimSpace(env.DeviceList[i].DeviceID)
		env.DeviceList[i].Name = strings.TrimSpace(env.DeviceList[i].Name)
		env.DeviceList[i].Manufacturer = strings.TrimSpace(env.DeviceList[i].Manufacturer)
		env.DeviceList[i].Status = strings.TrimSpace(env.DeviceList[i].Status)
	}
	return env, nil
}

func buildCatalogQueryXML(deviceID string, sn uint32) []byte {
	return []byte(fmt.Sprintf(
		"<?xml version=\"1.0\" encoding=\"GB2312\"?>\r\n<Query>\r\n<CmdType>Catalog</CmdType>\r\n<SN>%d</SN>\r\n<DeviceID>%s</DeviceID>\r\n</Query>\r\n",
		sn, deviceID,
	))
}

// BuildPlaySDP builds the GB/T 28181 live-play SDP body sent in SIP INVITE.
func BuildPlaySDP(channelID, rtpIP string, rtpPort int, tcpPassive bool, ssrc string) []byte {
	proto := "RTP/AVP"
	if tcpPassive {
		proto = "TCP/RTP/AVP"
	}
	var b strings.Builder
	b.WriteString("v=0\r\n")
	fmt.Fprintf(&b, "o=%s 0 0 IN IP4 %s\r\n", channelID, rtpIP)
	b.WriteString("s=Play\r\n")
	fmt.Fprintf(&b, "c=IN IP4 %s\r\n", rtpIP)
	b.WriteString("t=0 0\r\n")
	fmt.Fprintf(&b, "m=video %d %s 96 98 97\r\n", rtpPort, proto)
	b.WriteString("a=recvonly\r\n")
	b.WriteString("a=rtpmap:96 PS/90000\r\n")
	b.WriteString("a=rtpmap:98 H264/90000\r\n")
	b.WriteString("a=rtpmap:97 MPEG4/90000\r\n")
	if tcpPassive {
		b.WriteString("a=setup:passive\r\n")
		b.WriteString("a=connection:new\r\n")
	}
	fmt.Fprintf(&b, "y=%s\r\n", ssrc)
	return []byte(b.String())
}

// FormatSSRC formats a 10-digit GB/T 28181 live-play SSRC (0 + 5 domain digits + 4 seq digits).
func FormatSSRC(sipDomain string, seq uint32) string {
	digits := make([]byte, 0, 5)
	for i := 0; i < len(sipDomain); i++ {
		if sipDomain[i] >= '0' && sipDomain[i] <= '9' {
			digits = append(digits, sipDomain[i])
		}
	}
	part := "00000"
	if len(digits) >= 8 {
		part = string(digits[3:8])
	} else if len(digits) >= 5 {
		part = string(digits[len(digits)-5:])
	}
	n := seq % 9999
	if n == 0 {
		n = 1
	}
	return fmt.Sprintf("0%s%04d", part, n)
}

func randomHex(nBytes int) string {
	buf := make([]byte, nBytes)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

// ParseDigestHeader parses a SIP Authorization: Digest ... header into key-value pairs.
func ParseDigestHeader(header string) map[string]string {
	out := map[string]string{}
	header = strings.TrimSpace(header)
	if len(header) >= 6 && strings.EqualFold(header[:6], "Digest") {
		header = strings.TrimSpace(header[6:])
	}
	for header != "" {
		header = strings.TrimLeft(header, ", \t")
		if header == "" {
			break
		}
		eq := strings.IndexByte(header, '=')
		if eq <= 0 {
			break
		}
		key := strings.ToLower(strings.TrimSpace(header[:eq]))
		rest := strings.TrimSpace(header[eq+1:])
		var val string
		if strings.HasPrefix(rest, "\"") {
			rest = rest[1:]
			end := strings.IndexByte(rest, '"')
			if end < 0 {
				val = rest
				header = ""
			} else {
				val = rest[:end]
				header = rest[end+1:]
			}
		} else {
			comma := strings.IndexByte(rest, ',')
			if comma < 0 {
				val = strings.TrimSpace(rest)
				header = ""
			} else {
				val = strings.TrimSpace(rest[:comma])
				header = rest[comma+1:]
			}
		}
		out[key] = val
	}
	return out
}

// VerifyDigestAuth validates a SIP REGISTER Digest MD5 Authorization header.
func VerifyDigestAuth(method, authHeader, expectedUser, expectedRealm, expectedPassword, expectedNonce string) bool {
	params := ParseDigestHeader(authHeader)
	username := params["username"]
	realm := params["realm"]
	nonce := params["nonce"]
	uri := params["uri"]
	response := strings.ToLower(params["response"])
	if username == "" || realm == "" || nonce == "" || uri == "" || response == "" {
		return false
	}
	if expectedUser != "" && username != expectedUser {
		return false
	}
	if expectedRealm != "" && realm != expectedRealm {
		return false
	}
	if expectedNonce != "" && nonce != expectedNonce {
		return false
	}
	ha1 := md5Hex(username + ":" + realm + ":" + expectedPassword)
	ha2 := md5Hex(strings.ToUpper(method) + ":" + uri)
	var expected string
	if qop := strings.ToLower(params["qop"]); qop == "auth" || qop == "auth-int" {
		expected = md5Hex(fmt.Sprintf("%s:%s:%s:%s:%s:%s", ha1, nonce, params["nc"], params["cnonce"], qop, ha2))
	} else {
		expected = md5Hex(ha1 + ":" + nonce + ":" + ha2)
	}
	return subtle.ConstantTimeCompare([]byte(response), []byte(expected)) == 1
}

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}
