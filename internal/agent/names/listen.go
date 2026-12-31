package names

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// What the kernel calls the messages of nflog, from linux/netfilter/nfnetlink_log.h.
const (
	logMessage  = unix.NFNL_SUBSYS_ULOG << 8 // NFULNL_MSG_PACKET
	logConfig   = unix.NFNL_SUBSYS_ULOG<<8 | 1
	configKind  = 1 // NFULA_CFG_CMD
	configMode  = 2 // NFULA_CFG_MODE
	configCount = 5 // NFULA_CFG_QTHRESH
	bindGroup   = 1 // NFULNL_CFG_CMD_BIND
	copyPacket  = 2 // NFULNL_COPY_PACKET
	partDevice  = 5 // NFULA_IFINDEX_OUTDEV
	partPacket  = 9 // NFULA_PAYLOAD
	partMask    = 0x3fff
	maxPacket   = 1024
	// sizeofFamily is how long the part is that all messages of netfilter begin with.
	sizeofFamily = 4
)

// Listen learns from the answers of DNS servers that the firewall puts into a group of
// nflog, until ctx is done.
func (n *Names) Listen(ctx context.Context, group uint16) error {
	socket, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, unix.NETLINK_NETFILTER)
	if err != nil {
		return fmt.Errorf("listen to the firewall: %w", err)
	}
	file := os.NewFile(uintptr(socket), "nflog")
	defer file.Close()
	defer context.AfterFunc(ctx, func() { file.Close() })()
	mode := binary.BigEndian.AppendUint32(nil, maxPacket)
	for _, part := range [][]byte{attribute(configKind, []byte{bindGroup}), attribute(configMode, append(mode, copyPacket, 0)), attribute(configCount, binary.BigEndian.AppendUint32(nil, 1))} {
		if _, err := file.Write(configure(group, part)); err != nil {
			return fmt.Errorf("listen to the firewall: %w", err)
		}
	}
	buffer := make([]byte, 64<<10)
	for {
		length, err := file.Read(buffer)
		switch {
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, unix.ENOBUFS): // There were more than the agent could read.
			continue
		case err != nil:
			return fmt.Errorf("listen to the firewall: %w", err)
		}
		if err := n.hear(buffer[:length]); err != nil {
			return fmt.Errorf("listen to the firewall: %w", err)
		}
	}
}

func attribute(kind uint16, value []byte) []byte {
	part := binary.NativeEndian.AppendUint16(nil, uint16(unix.SizeofNlAttr+len(value)))
	part = append(binary.NativeEndian.AppendUint16(part, kind), value...)
	return append(part, make([]byte, aligned(len(part))-len(part))...)
}

func aligned(length int) int { return (length + unix.NLA_ALIGNTO - 1) &^ (unix.NLA_ALIGNTO - 1) }

// configure returns a message that sets something up for a group.
func configure(group uint16, part []byte) []byte {
	message := binary.NativeEndian.AppendUint32(nil, uint32(unix.SizeofNlMsghdr+sizeofFamily+len(part)))
	message = binary.NativeEndian.AppendUint16(message, logConfig)
	message = binary.NativeEndian.AppendUint16(message, unix.NLM_F_REQUEST)
	message = append(message, make([]byte, 8)...) // It needs no number, and no sender.
	message = append(message, unix.AF_UNSPEC, unix.NFNETLINK_V0)
	return append(binary.BigEndian.AppendUint16(message, group), part...)
}

// hear learns from what the kernel has sent, which can be several messages.
func (n *Names) hear(data []byte) error {
	messages, err := syscall.ParseNetlinkMessage(data)
	if err != nil {
		return err
	}
	for _, message := range messages {
		if message.Header.Type == unix.NLMSG_ERROR && len(message.Data) >= 4 {
			if code := int32(binary.NativeEndian.Uint32(message.Data)); code != 0 {
				return unix.Errno(-code)
			}
		}
		if message.Header.Type != logMessage || len(message.Data) < sizeofFamily {
			continue
		}
		var network string
		var packet []byte
		for rest := message.Data[sizeofFamily:]; len(rest) >= unix.SizeofNlAttr; {
			length := int(binary.NativeEndian.Uint16(rest))
			if length < unix.SizeofNlAttr || length > len(rest) {
				break
			}
			value := rest[unix.SizeofNlAttr:length]
			switch binary.NativeEndian.Uint16(rest[2:]) & partMask {
			case partDevice:
				if len(value) >= 4 {
					network = deviceName(int(binary.BigEndian.Uint32(value)))
				}
			case partPacket:
				packet = value
			}
			rest = rest[min(aligned(length), len(rest)):]
		}
		// The end of a long answer can be missing.
		if header, question, addresses, _ := read(payload(packet)); header.Response && len(addresses) > 0 && !n.hasAsked(header.ID, nameOf(question)) {
			n.Learn(Source{network, network == ""}, nameOf(question), addresses)
		}
	}
	return nil
}

// payload returns what a packet of UDP has. The firewall chooses only those.
func payload(packet []byte) []byte {
	if len(packet) == 0 {
		return nil
	}
	length := 40 // of the header of IPv6
	if packet[0]>>4 == 4 {
		length = int(packet[0]&0xf) * 4
	}
	const udp = 8
	if len(packet) < length+udp {
		return nil
	}
	return packet[length+udp:]
}
