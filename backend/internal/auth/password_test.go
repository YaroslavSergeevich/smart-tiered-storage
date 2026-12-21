package auth

import "testing"

func TestPassword(t *testing.T) {
	const password = " пароль "
	first, err := HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	second, err := HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	if first == second || !VerifyPassword(password, first) || !VerifyPassword(password, second) {
		t.Fatal("ожидались разные соли и успешная проверка исходного пароля")
	}
	if VerifyPassword("пароль", first) || VerifyPassword("неверный", first) || VerifyPassword(password, "повреждённый хеш") {
		t.Fatal("неверный пароль или повреждённый хеш принят")
	}
}
