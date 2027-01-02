package announce

import (
	"bufio"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// IrcMessage is one channel message from IRC.
type IrcMessage struct {
	Channel string `json:"channel"`
	Nick    string `json:"nick"`
	Text    string `json:"text"`
}

// IrcClientOptions configures an IRC client.
type IrcClientOptions struct {
	Host             string
	Port             int
	TLS              bool
	Nick             string
	ServerPassword   string
	NickServPassword string
	Channels         []string
	OnMessage        func(message IrcMessage)
	OnState          func(state string, detail string)
	Logger           *slog.Logger
	ConnectTimeoutMs int
}

// IrcClient is a minimal IRC announce client.
type IrcClient struct {
	opts       IrcClientOptions
	mu         sync.Mutex
	writeMu    sync.Mutex
	conn       net.Conn
	ready      bool
	closed     bool
	registered chan error
	closeOnce  sync.Once
}

// NewIrcClient creates an IRC client.
func NewIrcClient(opts IrcClientOptions) *IrcClient {
	return &IrcClient{opts: opts, registered: make(chan error, 1)}
}

// IsReady reports whether registration completed.
func (c *IrcClient) IsReady() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ready
}

func (c *IrcClient) emitState(state, detail string) {
	if c.opts.OnState != nil {
		c.opts.OnState(state, detail)
	}
}

func (c *IrcClient) timeout() time.Duration {
	ms := c.opts.ConnectTimeoutMs
	if ms <= 0 {
		ms = 20_000
	}
	return time.Duration(ms) * time.Millisecond
}

// Connect dials and registers; it returns when registration completes.
func (c *IrcClient) Connect() error {
	timeout := c.timeout()
	c.emitState("connecting", "")
	dialer := &net.Dialer{Timeout: timeout}
	address := net.JoinHostPort(c.opts.Host, strconv.Itoa(c.opts.Port))
	var conn net.Conn
	var err error
	if c.opts.TLS {
		tlsConfig := &tls.Config{ServerName: c.opts.Host, MinVersion: tls.VersionTLS12}
		conn, err = tls.DialWithDialer(dialer, "tcp", address, tlsConfig)
	} else {
		conn, err = dialer.Dial("tcp", address)
	}
	if err != nil {
		c.emitState("error", err.Error())
		return err
	}
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.SetKeepAlive(true)
		_ = tcp.SetKeepAlivePeriod(30 * time.Second)
	}
	c.mu.Lock()
	c.conn = conn
	c.closed = false
	c.mu.Unlock()
	go c.readLoop(conn)
	c.sendRegistration()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case regErr := <-c.registered:
		if regErr != nil {
			c.closeConn()
			return regErr
		}
		return nil
	case <-timer.C:
		c.closeConn()
		c.emitState("error", fmt.Sprintf("IRC connection to %s timed out", c.opts.Host))
		return fmt.Errorf("IRC connection to %s timed out", c.opts.Host)
	}
}

func (c *IrcClient) sendRegistration() {
	if c.opts.ServerPassword != "" {
		c.write("PASS " + c.opts.ServerPassword)
	}
	c.write("NICK " + c.opts.Nick)
	c.write("USER " + c.opts.Nick + " 0 * :Whydah")
}

func (c *IrcClient) write(line string) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.mu.Lock()
	conn := c.conn
	closed := c.closed
	c.mu.Unlock()
	if conn == nil || closed {
		return
	}
	_, _ = conn.Write([]byte(line + "\r\n"))
}

func (c *IrcClient) signalRegistered(err error) {
	select {
	case c.registered <- err:
	default:
	}
}

func (c *IrcClient) readLoop(conn net.Conn) {
	reader := bufio.NewReaderSize(conn, 64*1024)
	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			line = strings.TrimSuffix(line, "\n")
			line = strings.TrimSuffix(line, "\r")
			c.handleLine(line)
		}
		if err != nil {
			c.mu.Lock()
			wasClosed := c.closed
			wasReady := c.ready
			c.ready = false
			c.mu.Unlock()
			if !wasClosed {
				message := err.Error()
				if errors.Is(err, io.EOF) {
					message = "IRC connection closed"
				}
				c.emitState("error", message)
			}
			if !wasReady {
				c.signalRegistered(errors.New("IRC connection closed before registration"))
			}
			c.emitState("disconnected", "")
			return
		}
	}
}

func (c *IrcClient) handleLine(line string) {
	if line == "" {
		return
	}
	if strings.HasPrefix(line, "PING") {
		payload := ""
		if len(line) > 5 {
			payload = strings.TrimSpace(line[5:])
		}
		c.write("PONG " + payload)
		return
	}
	if numeric := numericPattern.FindStringSubmatch(line); len(numeric) > 1 {
		switch numeric[2] {
		case "001":
			if c.opts.NickServPassword != "" {
				c.write("PRIVMSG NickServ :IDENTIFY " + c.opts.NickServPassword)
			}
			for _, channel := range c.opts.Channels {
				c.write("JOIN " + channel)
			}
			c.mu.Lock()
			c.ready = true
			c.mu.Unlock()
			c.emitState("connected", "")
			c.signalRegistered(nil)
		case "433":
			c.write("NICK " + c.opts.Nick + "_")
		case "464":
			c.emitState("error", "IRC password rejected")
		}
		return
	}
	privateMessage := privateMessagePattern.FindStringSubmatch(line)
	if len(privateMessage) < 4 {
		return
	}
	channel := privateMessage[2]
	if !strings.HasPrefix(channel, "#") {
		return
	}
	matches := false
	for _, wanted := range c.opts.Channels {
		if strings.EqualFold(wanted, channel) {
			matches = true
			break
		}
	}
	if !matches {
		return
	}
	if c.opts.OnMessage != nil {
		c.opts.OnMessage(IrcMessage{Channel: channel, Nick: privateMessage[1], Text: privateMessage[3]})
	}
}

var numericPattern = regexp.MustCompile(`^:(\S+) (\d{3}) \S+ (.*)$`)
var privateMessagePattern = regexp.MustCompile(`^:([^!\s]+)!\S+ PRIVMSG (\S+) :(.*)$`)

func (c *IrcClient) closeConn() {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		conn := c.conn
		c.closed = true
		c.ready = false
		c.mu.Unlock()
		if conn != nil {
			_, _ = conn.Write([]byte("QUIT :Whydah shutting down\r\n"))
			_ = conn.Close()
		}
	})
}

// Close disconnects the client.
func (c *IrcClient) Close() {
	c.closeConn()
}

// ParsedAnnounce is the result of parseAnnounceLine.
type ParsedAnnounce struct {
	Title      string  `json:"title"`
	Category   *string `json:"category,omitempty"`
	SizeBytes  *int64  `json:"sizeBytes,omitempty"`
	Freeleech  bool    `json:"freeleech"`
	DetailsURL *string `json:"detailsUrl,omitempty"`
	Raw        string  `json:"raw"`
}

var (
	ircColorPattern     = regexp.MustCompile(`\x03\d{1,2}(?:,\d{1,2})?`)
	ircFormattingRegexp = regexp.MustCompile(`[\x02\x03\x0f\x16\x1d\x1f\x00]`)
	ircMultiSpace       = regexp.MustCompile(`[ \t]{2,}`)
	announcePrefix      = regexp.MustCompile(`(?i)^\s*(?:new[:\s]|\[new\])\s*`)
	freeleechPattern    = regexp.MustCompile(`(?i)\bfreeleech\b|\bfl\b`)
	urlPattern          = regexp.MustCompile(`(?i)https?://\S+`)
	categoryPattern     = regexp.MustCompile(`^\s*\[([^\]]{2,24})\]\s*`)
	categoryKeyword     = regexp.MustCompile(`(?i)movie|tv|series|anime|music|game|app|book|documentary|ebook`)
	sizePattern         = regexp.MustCompile(`(?i)([\d.,]+)\s*([KMGT]i?B)\b`)
	namedGroupPattern   = regexp.MustCompile(`\(\?<([A-Za-z][A-Za-z0-9_]*)>`)
	detailsURLPattern   = regexp.MustCompile(`(?i)[),.]+$`)
	sizeValuePattern    = regexp.MustCompile(`(?i)([\d.,]+)\s*([KMGT]i?B)`)
	trailingSizeDash    = regexp.MustCompile(`(?i)\s*-+\s*[\d.,]+\s*[KMGT]i?B\s*$`)
	trailingBracketSize = regexp.MustCompile(`(?i)\s*\[\s*[\d.,]+\s*[KMGT]i?B\s*\]\s*$`)
	trailingFreeleech   = regexp.MustCompile(`(?i)\s*-+\s*\[?\s*freeleech\s*\]?$`)
	trailingDash        = regexp.MustCompile(`\s*-+\s*$`)
	multiSpace          = regexp.MustCompile(`\s{2,}`)
)

// StripIrcFormatting removes IRC color/control codes.
func StripIrcFormatting(text string) string {
	out := ircColorPattern.ReplaceAllString(text, "")
	out = ircFormattingRegexp.ReplaceAllString(out, "")
	out = ircMultiSpace.ReplaceAllString(out, " ")
	return strings.TrimSpace(out)
}

func parseSizeText(text string) *int64 {
	match := sizeValuePattern.FindStringSubmatch(text)
	if len(match) < 3 {
		return nil
	}
	value, err := strconv.ParseFloat(strings.ReplaceAll(match[1], ",", "."), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	unit := strings.ToUpper(strings.ReplaceAll(match[2], "I", ""))
	exponent := map[string]int{"B": 0, "KB": 1, "MB": 2, "GB": 3, "TB": 4}[unit]
	bytes := int64(math.Round(value * math.Pow(1024, float64(exponent))))
	return &bytes
}

// ParseAnnounceLine mirrors parseAnnounceLine in announce/irc.ts.
func ParseAnnounceLine(text string, pattern *string) ParsedAnnounce {
	raw := strings.TrimSpace(text)
	clean := announcePrefix.ReplaceAllString(StripIrcFormatting(raw), "")
	freeleech := freeleechPattern.MatchString(clean)
	var detailsURL *string
	if found := urlPattern.FindString(clean); found != "" {
		trimmed := detailsURLPattern.ReplaceAllString(found, "")
		detailsURL = &trimmed
	}
	if pattern != nil && *pattern != "" {
		translated := namedGroupPattern.ReplaceAllString(*pattern, `(?P<$1>`)
		if re, err := regexp.Compile("(?i)" + translated); err == nil {
			if match := re.FindStringSubmatch(clean); match != nil {
				names := re.SubexpNames()
				groups := map[string]string{}
				for i, name := range names {
					if name != "" && i < len(match) {
						groups[name] = match[i]
					}
				}
				if titleValue, ok := groups["title"]; ok && titleValue != "" {
					category := (*string)(nil)
					if value, ok := groups["category"]; ok {
						trimmed := strings.TrimSpace(value)
						category = &trimmed
					}
					var sizeBytes *int64
					if value, ok := groups["size"]; ok && value != "" {
						sizeBytes = parseSizeText(value)
					}
					chosenDetails := detailsURL
					if value, ok := groups["url"]; ok && value != "" {
						chosenDetails = &value
					}
					return ParsedAnnounce{
						Title: strings.TrimSpace(titleValue), Category: category, SizeBytes: sizeBytes,
						Freeleech: freeleech, DetailsURL: chosenDetails, Raw: raw,
					}
				}
			}
		}
	}
	var category *string
	if match := categoryPattern.FindStringSubmatch(clean); len(match) > 1 {
		if categoryKeyword.MatchString(match[1]) {
			value := match[1]
			category = &value
			clean = clean[len(match[0]):]
		}
	}
	if detailsURL != nil {
		clean = strings.ReplaceAll(clean, *detailsURL, " ")
	}
	var sizeBytes *int64
	if match := sizePattern.FindString(clean); match != "" {
		sizeBytes = parseSizeText(match)
	}
	clean = trailingSizeDash.ReplaceAllString(clean, "")
	clean = trailingBracketSize.ReplaceAllString(clean, "")
	clean = trailingFreeleech.ReplaceAllString(clean, "")
	clean = trailingDash.ReplaceAllString(clean, "")
	clean = multiSpace.ReplaceAllString(clean, " ")
	clean = strings.TrimSpace(clean)
	return ParsedAnnounce{Title: clean, Category: category, SizeBytes: sizeBytes, Freeleech: freeleech, DetailsURL: detailsURL, Raw: raw}
}
