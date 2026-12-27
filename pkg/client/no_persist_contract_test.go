package client

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

func TestMessageNoPersistPropagatesToSendPacketAndWire(t *testing.T) {
	t.Run("populate and build preserve NoPersist", func(t *testing.T) {
		msg := Message{
			ClientMsgNo: "msg-nopersist-1",
			ChannelID:   "ch-1",
			ChannelType: frame.ChannelTypeGroup,
			Payload:     []byte("transient"),
			NoPersist:   true,
		}

		var populated frame.SendPacket
		if err := populateSendPacket(&populated, msg, 7); err != nil {
			t.Fatalf("populateSendPacket() error = %v", err)
		}
		if !populated.Framer.NoPersist {
			t.Fatalf("populateSendPacket() Framer.NoPersist = false, want true")
		}

		built, err := buildSendPacket(msg, 7)
		if err != nil {
			t.Fatalf("buildSendPacket() error = %v", err)
		}
		if !built.Framer.NoPersist {
			t.Fatalf("buildSendPacket() Framer.NoPersist = false, want true")
		}

		msg.NoPersist = false
		if err := populateSendPacket(&populated, msg, 8); err != nil {
			t.Fatalf("populateSendPacket(persistent) error = %v", err)
		}
		if populated.Framer.NoPersist {
			t.Fatalf("populateSendPacket(persistent) Framer.NoPersist = true, want false")
		}
	})

	t.Run("wire SEND preserves NoPersist bit", func(t *testing.T) {
		c, serverConn, err := newPipeClientServer(Config{})
		if err != nil {
			t.Fatalf("newPipeClientServer() error = %v", err)
		}
		defer func() {
			_ = c.Close()
			_ = serverConn.Close()
		}()

		seen := make(chan bool, 2)
		serverErr := make(chan error, 1)
		go func() {
			f, err := readTestFrame(serverConn)
			if err != nil {
				serverErr <- err
				return
			}
			if _, ok := f.(*frame.ConnectPacket); !ok {
				serverErr <- fmt.Errorf("unexpected frame %T, want ConnectPacket", f)
				return
			}
			if err := writeTestFrame(serverConn, &frame.ConnackPacket{
				Framer:        frame.Framer{FrameType: frame.CONNACK, HasServerVersion: true},
				ServerVersion: frame.LatestVersion,
				ReasonCode:    frame.ReasonSuccess,
				NodeId:        1,
			}); err != nil {
				serverErr <- err
				return
			}
			for range 2 {
				f, err := readTestFrame(serverConn)
				if err != nil {
					serverErr <- err
					return
				}
				send, ok := f.(*frame.SendPacket)
				if !ok {
					serverErr <- fmt.Errorf("unexpected frame %T, want SendPacket", f)
					return
				}
				seen <- send.Framer.NoPersist
				if err := writeTestFrame(serverConn, &frame.SendackPacket{
					Framer:      frame.Framer{FrameType: frame.SENDACK},
					ClientSeq:   send.ClientSeq,
					ClientMsgNo: send.ClientMsgNo,
					MessageID:   int64(send.ClientSeq),
					MessageSeq:  send.ClientSeq,
					ReasonCode:  frame.ReasonSuccess,
				}); err != nil {
					serverErr <- err
					return
				}
			}
			serverErr <- nil
		}()

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if _, err := c.Connect(ctx, ConnectOptions{UID: "u1", DeviceID: "d1", DeviceFlag: frame.APP}); err != nil {
			t.Fatalf("Connect() error = %v", err)
		}

		if _, err := c.Send(ctx, Message{
			ClientMsgNo: "wire-transient",
			ChannelID:   "ch-1",
			ChannelType: frame.ChannelTypePerson,
			Payload:     []byte("hi"),
			NoPersist:   true,
		}); err != nil {
			t.Fatalf("Send(NoPersist=true) error = %v", err)
		}
		if _, err := c.Send(ctx, Message{
			ClientMsgNo: "wire-durable",
			ChannelID:   "ch-1",
			ChannelType: frame.ChannelTypePerson,
			Payload:     []byte("hi"),
			NoPersist:   false,
		}); err != nil {
			t.Fatalf("Send(NoPersist=false) error = %v", err)
		}

		if err := <-serverErr; err != nil {
			t.Fatalf("pipe server error = %v", err)
		}
		if first := <-seen; !first {
			t.Fatalf("first wire SEND NoPersist = false, want true")
		}
		if second := <-seen; second {
			t.Fatalf("second wire SEND NoPersist = true, want false")
		}
	})
}
