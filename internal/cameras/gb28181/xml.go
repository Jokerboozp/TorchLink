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

// RecordItem represents one historical recording segment returned in a GB/T 28181 RecordInfo MESSAGE.
type RecordItem struct {
	DeviceID  string `xml:"DeviceID" json:"deviceId"`
	Name      string `xml:"Name" json:"name"`
	FilePath  string `xml:"FilePath" json:"filePath"`
	Address   string `xml:"Address" json:"address"`
	StartTime string `xml:"StartTime" json:"startTime"`
	EndTime   string `xml:"EndTime" json:"endTime"`
	Secrecy   int    `xml:"Secrecy" json:"secrecy"`
	Type      string `xml:"Type" json:"type"`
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
	RecordList []RecordItem     `xml:"RecordList>Item"`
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
	for i := range env.RecordList {
		env.RecordList[i].DeviceID = strings.TrimSpace(env.RecordList[i].DeviceID)
		env.RecordList[i].Name = strings.TrimSpace(env.RecordList[i].Name)
		env.RecordList[i].StartTime = strings.TrimSpace(env.RecordList[i].StartTime)
		env.RecordList[i].EndTime = strings.TrimSpace(env.RecordList[i].EndTime)
		env.RecordList[i].Type = strings.TrimSpace(env.RecordList[i].Type)
	}
	return env, nil
}

// EncodePTZCommand encodes a standard GB/T 28181 8-byte A9 PTZ command (16 uppercase hex chars).
// Supported commands: up, down, left, right, zoom_in, zoom_out, stop. Speed is clamped to [1, 255].
func EncodePTZCommand(cmd string, speed int) (string, error) {
	if speed <= 0 {
		speed = 128
	}
	if speed > 255 {
		speed = 255
	}
	var b [8]byte
	b[0] = 0xA5
	b[1] = 0x0F
	b[2] = 0x01
	switch strings.ToLower(strings.TrimSpace(cmd)) {
	case "stop":
		b[3] = 0x00
	case "right":
		b[3] = 0x01
		b[4] = byte(speed)
	case "left":
		b[3] = 0x02
		b[4] = byte(speed)
	case "down":
		b[3] = 0x04
		b[5] = byte(speed)
	case "up":
		b[3] = 0x08
		b[5] = byte(speed)
	case "zoom_in":
		b[3] = 0x10
		b[6] = byte((speed>>4)&0x0F) << 4
	case "zoom_out":
		b[3] = 0x20
		b[6] = byte((speed>>4)&0x0F) << 4
	default:
		return "", fmt.Errorf("不支持的云台指令 %q（仅支持 up/down/left/right/zoom_in/zoom_out/stop）", cmd)
	}
	var sum int
	for i := 0; i < 7; i++ {
		sum += int(b[i])
	}
	b[7] = byte(sum & 0xFF)
	return strings.ToUpper(hex.EncodeToString(b[:])), nil
}

func buildPTZControlXML(channelID, ptzHex string, sn uint32) []byte {
	return []byte(fmt.Sprintf(
		"<?xml version=\"1.0\" encoding=\"GB2312\"?>\r\n<Control>\r\n<CmdType>DeviceControl</CmdType>\r\n<SN>%d</SN>\r\n<DeviceID>%s</DeviceID>\r\n<PTZCmd>%s</PTZCmd>\r\n</Control>\r\n",
		sn, channelID, ptzHex,
	))
}

func buildRecordInfoQueryXML(channelID, startTime, endTime string, sn uint32) []byte {
	return []byte(fmt.Sprintf(
		"<?xml version=\"1.0\" encoding=\"GB2312\"?>\r\n<Query>\r\n<CmdType>RecordInfo</CmdType>\r\n<SN>%d</SN>\r\n<DeviceID>%s</DeviceID>\r\n<StartTime>%s</StartTime>\r\n<EndTime>%s</EndTime>\r\n<Secrecy>0</Secrecy>\r\n<Type>all</Type>\r\n</Query>\r\n",
		sn, channelID, startTime, endTime,
	))
}

func buildSessionSDP(sessionName, channelID, rtpIP string, rtpPort int, tcpPassive bool, ssrc string, startUnix, endUnix int64) []byte {
	proto := "RTP/AVP"
	if tcpPassive {
		proto = "TCP/RTP/AVP"
	}
	var b strings.Builder
	b.WriteString("v=0\r\n")
	fmt.Fprintf(&b, "o=%s 0 0 IN IP4 %s\r\n", channelID, rtpIP)
	fmt.Fprintf(&b, "s=%s\r\n", sessionName)
	if sessionName == "Playback" {
		fmt.Fprintf(&b, "u=%s:0\r\n", channelID)
	}
	fmt.Fprintf(&b, "c=IN IP4 %s\r\n", rtpIP)
	fmt.Fprintf(&b, "t=%d %d\r\n", startUnix, endUnix)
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

// BuildPlaybackSDP builds the GB/T 28181 historical playback SDP body (s=Playback).
func BuildPlaybackSDP(channelID, rtpIP string, rtpPort int, tcpPassive bool, ssrc string, startUnix, endUnix int64) []byte {
	return buildSessionSDP("Playback", channelID, rtpIP, rtpPort, tcpPassive, ssrc, startUnix, endUnix)
}

// FormatPlaybackSSRC formats a 10-digit GB/T 28181 playback SSRC (prefix '1').
func FormatPlaybackSSRC(sipDomain string, seq uint32) string {
	return "1" + FormatSSRC(sipDomain, seq)[1:]
}

func buildCatalogQueryXML(deviceID string, sn uint32) []byte {
	return []byte(fmt.Sprintf(
		"<?xml version=\"1.0\" encoding=\"GB2312\"?>\r\n<Query>\r\n<CmdType>Catalog</CmdType>\r\n<SN>%d</SN>\r\n<DeviceID>%s</DeviceID>\r\n</Query>\r\n",
		sn, deviceID,
	))
}

// BuildPlaySDP builds the GB/T 28181 live-play SDP body sent in SIP INVITE.
func BuildPlaySDP(channelID, rtpIP string, rtpPort int, tcpPassive bool, ssrc string) []byte {
	return buildSessionSDP("Play", channelID, rtpIP, rtpPort, tcpPassive, ssrc, 0, 0)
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
