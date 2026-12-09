package chat

import (
	"context"
	"path/filepath"
	"testing"
)

func TestFileChatStoreGroupOwnerAndAnnouncement(t *testing.T) {
	store := NewFileChatStore(filepath.Join(t.TempDir(), "chat.json"))
	ctx := context.Background()
	channel, err := store.EnsureGroup(ctx, "owner", []string{"alice", "bob"})
	if err != nil {
		t.Fatalf("EnsureGroup: %v", err)
	}

	settings, err := store.EnsureGroupOwner(ctx, channel.ID, "Owner")
	if err != nil {
		t.Fatalf("EnsureGroupOwner: %v", err)
	}
	if settings.OwnerUsername != "owner" {
		t.Fatalf("owner = %q, want owner", settings.OwnerUsername)
	}

	settings, err = store.EnsureGroupOwner(ctx, channel.ID, "alice")
	if err != nil {
		t.Fatalf("EnsureGroupOwner second call: %v", err)
	}
	if settings.OwnerUsername != "owner" {
		t.Fatalf("second caller replaced owner: %q", settings.OwnerUsername)
	}

	settings, err = store.UpdateGroupAnnouncement(ctx, channel.ID, "  上午十点开会  ")
	if err != nil {
		t.Fatalf("UpdateGroupAnnouncement: %v", err)
	}
	if settings.Announcement != "上午十点开会" {
		t.Fatalf("announcement = %q", settings.Announcement)
	}
	if settings.OwnerUsername != "owner" {
		t.Fatalf("announcement update changed owner: %q", settings.OwnerUsername)
	}
	if settings.AnnouncementVersion == 0 || settings.AnnouncementUpdatedAt == 0 {
		t.Fatalf("announcement version was not recorded: %#v", settings)
	}
	if !containsUsername(settings.AnnouncementReadBy, "owner") || containsUsername(settings.AnnouncementReadBy, "alice") {
		t.Fatalf("new announcement read state = %#v, want owner only", settings.AnnouncementReadBy)
	}

	settings, err = store.MarkGroupAnnouncementRead(ctx, channel.ID, "Alice")
	if err != nil {
		t.Fatalf("MarkGroupAnnouncementRead: %v", err)
	}
	if !containsUsername(settings.AnnouncementReadBy, "owner") || !containsUsername(settings.AnnouncementReadBy, "alice") {
		t.Fatalf("read state after acknowledge = %#v", settings.AnnouncementReadBy)
	}

	settings, err = store.UpdateGroupAnnouncement(ctx, channel.ID, "下午三点开会")
	if err != nil {
		t.Fatalf("UpdateGroupAnnouncement second call: %v", err)
	}
	if containsUsername(settings.AnnouncementReadBy, "alice") {
		t.Fatalf("new version retained stale read state: %#v", settings.AnnouncementReadBy)
	}
}
