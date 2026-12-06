package util

import (
	crand "crypto/rand"
	"encoding/hex"
	mrand "math/rand"
	"os"
	"strconv"
	"time"
)

func init() { mrand.Seed(time.Now().UnixNano()) }

func SleepMS(ms int) {
	if ms <= 0 {
		return
	}
	time.Sleep(time.Duration(ms) * time.Millisecond)
}

func ShouldFail(rate float64) bool {
	if rate <= 0 {
		return false
	}
	if rate >= 1 {
		return true
	}
	return mrand.Float64() < rate
}

func RandID(nbytes int) string {
	b := make([]byte, nbytes)
	_, _ = crand.Read(b)
	return hex.EncodeToString(b)
}

func Env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func EnvInt(key string, fallback int) int {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return parsed
}

func EnvFloat(key string, fallback float64) float64 {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return fallback
	}
	return parsed
}
