package sign

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSigner_SignVerify(t *testing.T) {
	s, err := New([]byte("test-secret-32-bytes-long-enough"), WithMaxTTL(time.Hour))
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	expires := time.Now().Add(10 * time.Minute).Unix()
	token, err := s.Sign(Payload{Op: "upload", Key: "images/a.png", Expires: expires, MaxBytes: 1024})
	if err != nil {
		t.Fatalf("Sign() error: %v", err)
	}

	got, err := s.Verify(token)
	if err != nil {
		t.Fatalf("Verify() error: %v", err)
	}
	if got.Op != "upload" || got.Key != "images/a.png" || got.MaxBytes != 1024 || got.Expires != expires {
		t.Fatalf("Verify() payload = %+v, want op=upload key=images/a.png max=1024 exp=%d", got, expires)
	}
}

func TestSigner_TamperRejected(t *testing.T) {
	s, err := New([]byte("secret"))
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	token, err := s.Sign(Payload{Op: "download", Key: "a/b.txt", Expires: time.Now().Add(time.Minute).Unix()})
	if err != nil {
		t.Fatalf("Sign() error: %v", err)
	}

	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		t.Fatalf("token format = %q", token)
	}
	// 篡改 MAC
	if _, err := s.Verify(parts[0] + ".AAAA"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("tampered mac error = %v, want ErrInvalidToken", err)
	}
	// 篡改 payload（保留原 MAC，替换编码后的载荷）
	tamperedPayload := base64.RawURLEncoding.EncodeToString([]byte(`{"op":"download","key":"a/c.txt"}`))
	if _, err := s.Verify(tamperedPayload + "." + parts[1]); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("tampered payload error = %v, want ErrInvalidToken", err)
	}
	// 用另一密钥签发的 token 也必须被拒绝
	other, err := New([]byte("other-secret"))
	if err != nil {
		t.Fatalf("New(other) error: %v", err)
	}
	otherToken, err := other.Sign(Payload{Op: "download", Key: "a/b.txt", Expires: time.Now().Add(time.Minute).Unix()})
	if err != nil {
		t.Fatalf("other.Sign() error: %v", err)
	}
	if _, err := s.Verify(otherToken); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("other key error = %v, want ErrInvalidToken", err)
	}
}

func TestSigner_Expired(t *testing.T) {
	s, err := New([]byte("secret"), WithMaxTTL(time.Hour))
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	// Sign 会钳制到 maxTTL 内，因此直接构造一个已过期的合法 token：
	// 先签发一个短 TTL 签名器，再等待过期。
	short, err := New([]byte("secret"), WithMaxTTL(time.Second))
	if err != nil {
		t.Fatalf("New(short) error: %v", err)
	}
	token, err := short.Sign(Payload{Op: "download", Key: "x", Expires: time.Now().Add(time.Second).Unix()})
	if err != nil {
		t.Fatalf("Sign() error: %v", err)
	}
	// 过期判断按秒比较，等待 2 秒确保跨过 exp 所在的整秒
	time.Sleep(2 * time.Second)
	if _, err := s.Verify(token); !errors.Is(err, ErrExpired) {
		t.Fatalf("expired error = %v, want ErrExpired", err)
	}
}

func TestSigner_MaxTTLClamp(t *testing.T) {
	s, err := New([]byte("secret"), WithMaxTTL(time.Minute))
	if err != nil {
		t.Fatalf("New() error: %v", err)
	}
	token, err := s.Sign(Payload{Op: "upload", Key: "x", Expires: time.Now().Add(24 * time.Hour).Unix()})
	if err != nil {
		t.Fatalf("Sign() error: %v", err)
	}
	got, err := s.Verify(token)
	if err != nil {
		t.Fatalf("Verify() error: %v", err)
	}
	if remain := time.Until(time.Unix(got.Expires, 0)); remain <= 0 || remain > time.Minute+time.Second {
		t.Fatalf("clamped expiry remaining = %v, want <= 1m", remain)
	}
}

func TestNew_InvalidArgs(t *testing.T) {
	if _, err := New(nil); !errors.Is(err, ErrEmptySecret) {
		t.Fatalf("New(nil) error = %v, want ErrEmptySecret", err)
	}
	if _, err := New([]byte("secret"), WithMaxTTL(0)); err == nil {
		t.Fatal("New(WithMaxTTL(0)) expected error")
	}
}
