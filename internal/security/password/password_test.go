package password

import "testing"

func TestHashAndVerify(t *testing.T) {
	hash, err := Hash("correct horse battery staple")
	if err != nil {
		t.Fatalf("Hash() error = %v", err)
	}
	if ok, err := Verify(hash, "correct horse battery staple"); err != nil || !ok {
		t.Fatalf("Verify(correct) = (%v, %v), want true", ok, err)
	}
	if ok, err := Verify(hash, "wrong"); err != nil || ok {
		t.Fatalf("Verify(wrong) = (%v, %v), want false", ok, err)
	}
	if NeedsRehash(hash) {
		t.Fatal("NeedsRehash(argon2) = true, want false")
	}
}

func TestVerifyNodeArgon2Fixture(t *testing.T) {
	const stored = "$argon2id$v=19$m=65536,t=3,p=4$2wN3rMYNPS9nanatzCfVHA$XzaotRHUcBWI+hf0r8r03GetVilKmmUQw/+4jmZfEAI"
	if ok, err := Verify(stored, "plan-probe-password"); err != nil || !ok {
		t.Fatalf("Verify(fixture) = (%v, %v), want true", ok, err)
	}
	if ok, err := Verify(stored, "wrong"); err != nil || ok {
		t.Fatalf("Verify(fixture wrong) = (%v, %v), want false", ok, err)
	}
}

func TestVerifyLegacyScrypt(t *testing.T) {
	const stored = "scrypt$16384$8$1$AAAAAAAAAAAAAAAAAAAAAA==$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	// The vector above has a zero salt/key and is only used to prove parsing.
	if ok, err := Verify(stored, "anything"); err != nil || ok {
		t.Fatalf("Verify(zero scrypt) = (%v, %v), want false", ok, err)
	}
	if !NeedsRehash(stored) {
		t.Fatal("NeedsRehash(scrypt) = false, want true")
	}
}
