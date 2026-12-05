package bridge

import (
"bytes"
"context"
"crypto/rand"
"encoding/binary"
"net"
"sync"
"time"
)

type DesyncTechnique string

const (
TechFakeDisorder DesyncTechnique = "fake-disorder"
TechFakeTTL DesyncTechnique = "fake-ttl"
TechFakeBadSeq DesyncTechnique = "fake-badseq"
TechFakeBadSum DesyncTechnique = "fake-badsum"
TechFakeOOB DesyncTechnique = "fake-oob"
TechSplitSNI DesyncTechnique = "split-sni"
TechSplitHTTP DesyncTechnique = "split-http"
TechDisorder DesyncTechnique = "disorder"
TechHTTPHostCase DesyncTechnique = "http-hostcase"
TechHTTPSpace DesyncTechnique = "http-space"
)

type DPIEngineConfig struct {
ListenAddr string
TargetAddr string
Technique DesyncTechnique
FakeTTL int
SplitPos int
FakeSNI string
DelayBetweenMs int
Verbose bool
}

type EngineStats struct {
PacketsProcessed int64
FakePacketsSent int64
ChunksDisordered int64
BytesProxied int64
ConnectionsCount int64
}

type Desynchronizer struct {
config DPIEngineConfig
stats EngineStats
mu sync.Mutex
}

func NewDesynchronizer(cfg DPIEngineConfig) *Desynchronizer {
return &Desynchronizer{config: cfg}
}

func GenerateFakeClientHello(fakeSNI string) []byte {
if fakeSNI == "" {
fakeSNI = "gosuslugi.ru"
}
sniBytes := []byte(fakeSNI)
sniLen := len(sniBytes)

var sniExt bytes.Buffer
binary.Write(&sniExt, binary.BigEndian, uint16(0x0000))
binary.Write(&sniExt, binary.BigEndian, uint16(sniLen+5))
binary.Write(&sniExt, binary.BigEndian, uint16(sniLen+3))
sniExt.WriteByte(0x00)
binary.Write(&sniExt, binary.BigEndian, uint16(sniLen))
sniExt.Write(sniBytes)

var supVers bytes.Buffer
binary.Write(&supVers, binary.BigEndian, uint16(0x002b))
binary.Write(&supVers, binary.BigEndian, uint16(0x0003))
supVers.WriteByte(0x02)
binary.Write(&supVers, binary.BigEndian, uint16(0x0304))

allExts := append(sniExt.Bytes(), supVers.Bytes()...)

var clientHello bytes.Buffer
binary.Write(&clientHello, binary.BigEndian, uint16(0x0303))
randomBytes := make([]byte, 32)
rand.Read(randomBytes)
clientHello.Write(randomBytes)
clientHello.WriteByte(0x00)

cipherSuites := []uint16{0x1301, 0x1302, 0x1303, 0xc02b, 0xc02f}
binary.Write(&clientHello, binary.BigEndian, uint16(len(cipherSuites)*2))
for _, cs := range cipherSuites {
binary.Write(&clientHello, binary.BigEndian, cs)
}

clientHello.WriteByte(0x01)
clientHello.WriteByte(0x00)
binary.Write(&clientHello, binary.BigEndian, uint16(len(allExts)))
clientHello.Write(allExts)

chPayload := clientHello.Bytes()
var hsRecord bytes.Buffer
hsRecord.WriteByte(0x01)
hsRecord.WriteByte(byte((len(chPayload) >> 16) & 0xff))
hsRecord.WriteByte(byte((len(chPayload) >> 8) & 0xff))
hsRecord.WriteByte(byte(len(chPayload) & 0xff))
hsRecord.Write(chPayload)

hsBytes := hsRecord.Bytes()
var tlsRecord bytes.Buffer
tlsRecord.WriteByte(0x16)
binary.Write(&tlsRecord, binary.BigEndian, uint16(0x0301))
binary.Write(&tlsRecord, binary.BigEndian, uint16(len(hsBytes)))
tlsRecord.Write(hsBytes)

return tlsRecord.Bytes()
}

func ExtractSNI(data []byte) (string, int) {
if len(data) < 5 || data[0] != 0x16 || data[1] != 0x03 {
return "", -1
}
recordLen := int(binary.BigEndian.Uint16(data[3:5]))
if len(data) < 5+recordLen || data[5] != 0x01 {
return "", -1
}

pos := 9 + 34
if pos >= len(data) {
return "", -1
}
sessionIDLen := int(data[pos])
pos += 1 + sessionIDLen

if pos+2 > len(data) {
return "", -1
}
cipherSuitesLen := int(binary.BigEndian.Uint16(data[pos : pos+2]))
pos += 2 + cipherSuitesLen

if pos >= len(data) {
return "", -1
}
compMethodsLen := int(data[pos])
pos += 1 + compMethodsLen

if pos+2 > len(data) {
return "", -1
}
extensionsLen := int(binary.BigEndian.Uint16(data[pos : pos+2]))
pos += 2
end := pos + extensionsLen
if end > len(data) {
end = len(data)
}

for pos+4 <= end {
extType := binary.BigEndian.Uint16(data[pos : pos+2])
extLen := int(binary.BigEndian.Uint16(data[pos+2 : pos+4]))
pos += 4
if extType == 0x0000 {
sniEnd := pos + extLen
if sniEnd > end {
sniEnd = end
}
sniPos := pos + 2
for sniPos+3 <= sniEnd {
nameType := data[sniPos]
nameLen := int(binary.BigEndian.Uint16(data[sniPos+1 : sniPos+3]))
sniPos += 3
if nameType == 0x00 && sniPos+nameLen <= sniEnd {
return string(data[sniPos : sniPos+nameLen]), sniPos
}
sniPos += nameLen
}
}
pos += extLen
}
return "", -1
}

func (d *Desynchronizer) ApplyDesync(serverConn net.Conn, clientData []byte) error {
d.mu.Lock()
d.stats.PacketsProcessed++
d.mu.Unlock()

sni, sniOffset := ExtractSNI(clientData)
isTLS := sni != ""

if !isTLS {
_, err := serverConn.Write(clientData)
return err
}

switch d.config.Technique {
case TechSplitSNI:
splitPoint := d.config.SplitPos
if splitPoint <= 0 || splitPoint >= len(clientData) {
if isTLS && sniOffset > 0 {
splitPoint = sniOffset + 2
} else {
splitPoint = 2
}
}
firstChunk := clientData[:splitPoint]
secondChunk := clientData[splitPoint:]

if _, err := serverConn.Write(firstChunk); err != nil {
return err
}
if d.config.DelayBetweenMs > 0 {
time.Sleep(time.Duration(d.config.DelayBetweenMs) * time.Millisecond)
}
if _, err := serverConn.Write(secondChunk); err != nil {
return err
}
d.mu.Lock()
d.stats.ChunksDisordered++
d.mu.Unlock()

case TechFakeTTL, TechFakeDisorder:
fakeData := GenerateFakeClientHello(d.config.FakeSNI)
if _, err := serverConn.Write(fakeData); err != nil {
return err
}
d.mu.Lock()
d.stats.FakePacketsSent++
d.mu.Unlock()

if d.config.DelayBetweenMs > 0 {
time.Sleep(time.Duration(d.config.DelayBetweenMs) * time.Millisecond)
}
if _, err := serverConn.Write(clientData); err != nil {
return err
}

default:
if _, err := serverConn.Write(clientData); err != nil {
return err
}
}
return nil
}

type DPIAwareDialer struct {
BaseDialer *net.Dialer
DesyncConfig DPIEngineConfig
Desynchronizer *Desynchronizer
}

type DesyncConn struct {
net.Conn
engine *Desynchronizer
firstWrite bool
}

func (c *DesyncConn) Write(b []byte) (n int, err error) {
if c.firstWrite {
c.firstWrite = false
if err := c.engine.ApplyDesync(c.Conn, b); err != nil {
return 0, err
}
return len(b), nil
}
return c.Conn.Write(b)
}

func (d *DPIAwareDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
rawConn, err := d.BaseDialer.DialContext(ctx, network, addr)
if err != nil {
return nil, err
}
return &DesyncConn{
Conn: rawConn,
engine: d.Desynchronizer,
firstWrite: true,
}, nil
}
