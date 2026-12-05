package bridge

import (
"encoding/binary"
"net"
"syscall"
)

type RawPacketBuilder struct {
SrcIP net.IP
DstIP net.IP
SrcPort uint16
DstPort uint16
SeqNum uint32
AckNum uint32
Flags uint8
Window uint16
}

const (
FlagFIN = 0x01
FlagSYN = 0x02
FlagRST = 0x04
FlagPSH = 0x08
FlagACK = 0x10
FlagURG = 0x20
)

func CalculateChecksum(data []byte) uint16 {
var sum uint32
length := len(data)
for i := 0; i < length-1; i += 2 {
sum += uint32(binary.BigEndian.Uint16(data[i : i+2]))
}
if length%2 == 1 {
sum += uint32(data[length-1]) << 8
}
for (sum >> 16) > 0 {
sum = (sum & 0xffff) + (sum >> 16)
}
return ^uint16(sum)
}

func (r *RawPacketBuilder) BuildIPv4TCPPacket(ttl uint8, payload []byte, corruptChecksum bool, badSeqOffset int64) []byte {
srcIPv4 := r.SrcIP.To4()
dstIPv4 := r.DstIP.To4()
if srcIPv4 == nil || dstIPv4 == nil {
return nil
}

ipHeaderLen := 20
tcpHeaderLen := 20
totalLen := ipHeaderLen + tcpHeaderLen + len(payload)

packet := make([]byte, totalLen)

packet[0] = 0x45
packet[1] = 0x00
binary.BigEndian.PutUint16(packet[2:4], uint16(totalLen))
binary.BigEndian.PutUint16(packet[4:6], 54321)
binary.BigEndian.PutUint16(packet[6:8], 0x4000)
packet[8] = ttl
packet[9] = syscall.IPPROTO_TCP
copy(packet[12:16], srcIPv4)
copy(packet[16:20], dstIPv4)

ipChecksum := CalculateChecksum(packet[:ipHeaderLen])
binary.BigEndian.PutUint16(packet[10:12], ipChecksum)

tcpOffset := ipHeaderLen
binary.BigEndian.PutUint16(packet[tcpOffset:tcpOffset+2], r.SrcPort)
binary.BigEndian.PutUint16(packet[tcpOffset+2:tcpOffset+4], r.DstPort)

effSeq := uint32(int64(r.SeqNum) + badSeqOffset)
binary.BigEndian.PutUint32(packet[tcpOffset+4:tcpOffset+8], effSeq)
binary.BigEndian.PutUint32(packet[tcpOffset+8:tcpOffset+12], r.AckNum)

packet[tcpOffset+12] = 0x50
packet[tcpOffset+13] = r.Flags
binary.BigEndian.PutUint16(packet[tcpOffset+14:tcpOffset+16], r.Window)

copy(packet[tcpOffset+tcpHeaderLen:], payload)

pseudoHeader := make([]byte, 12+tcpHeaderLen+len(payload))
copy(pseudoHeader[0:4], srcIPv4)
copy(pseudoHeader[4:8], dstIPv4)
pseudoHeader[8] = 0
pseudoHeader[9] = syscall.IPPROTO_TCP
binary.BigEndian.PutUint16(pseudoHeader[10:12], uint16(tcpHeaderLen+len(payload)))
copy(pseudoHeader[12:], packet[tcpOffset:])

tcpChecksum := CalculateChecksum(pseudoHeader)
if corruptChecksum {
tcpChecksum ^= 0xbeef
}
binary.BigEndian.PutUint16(packet[tcpOffset+16:tcpOffset+18], tcpChecksum)

return packet
}
