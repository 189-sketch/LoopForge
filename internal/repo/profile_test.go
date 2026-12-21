package repo

import (
	"agentflow/internal/domain"
	"errors"
	"testing"
)

func TestUpdateOwnProfile(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	u, err := s.CreateLocalAccount("profile-user", "initial-pass", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{" ", "bad\nname"} {
		if !errors.Is(s.UpdateOwnProfile(u.ID, name, "", ""), ErrProfileName) {
			t.Fatal("accepted invalid name")
		}
	}
	if !errors.Is(s.UpdateOwnProfile(u.ID, "未保存", "wrong", "new-password"), ErrCurrentPassword) {
		t.Fatal("accepted wrong password")
	}
	if got, _ := s.User(u.ID); got.ChineseName != u.LoginName {
		t.Fatal("partial save")
	}
	if err := s.UpdateOwnProfile(u.ID, "  张三  ", "initial-pass", "new-password"); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.User(u.ID); got.ChineseName != "张三" || got.LoginName != u.LoginName || s.CheckLocalPassword(u.ID, "initial-pass") || !s.CheckLocalPassword(u.ID, "new-password") {
		t.Fatal("profile not saved")
	}
	if err := s.PutUser(domain.User{LoginName: "external-user"}); err != nil {
		t.Fatal(err)
	}
	ext, _ := s.UserByLoginName("external-user")
	if err := s.UpdateOwnProfile(ext.ID, "李四", "", ""); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(s.UpdateOwnProfile(ext.ID, "李四", "", "new-password"), ErrCurrentPassword) || s.HasLocalPassword(ext.ID) {
		t.Fatal("created local password")
	}
}
