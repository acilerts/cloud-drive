package main

import (
	"fmt"

	"github.com/acilerts/cloud-drive/internal/events"
)

func actionOf(e StoredEvent) string {
	switch e.Type {
	case events.SubjNodeCreated:
		if e.SubjectKind == events.KindFolder {
			return "folder.create"
		}
		return "file.upload"
	case events.SubjNodeRenamed:
		return "rename"
	case events.SubjNodeDeleted:
		if e.SubjectKind == events.KindFolder {
			return "folder.delete"
		}
		return "file.delete"
	case events.SubjVersionUploaded:
		return "file.version"
	case events.SubjFileDownloaded:
		return "file.download"
	case events.SubjShareCreated:
		return "share.create"
	case events.SubjShareRevoked:
		return "share.revoke"
	case events.SubjGroupCreated:
		return "group.create"
	case events.SubjGroupDeleted:
		return "group.delete"
	case events.SubjMemberAdded:
		return "group.member.add"
	case events.SubjMemberRemoved:
		return "group.member.remove"
	}
	return "other"
}

func describe(e StoredEvent, name string) string {
	if name == "" {
		name = "(nepoznato)"
	}
	folder := e.SubjectKind == events.KindFolder
	switch e.Type {
	case events.SubjNodeCreated:
		if folder {
			return fmt.Sprintf("Kreiran folder „%s“", name)
		}
		return fmt.Sprintf("Otpremljena datoteka „%s“", name)
	case events.SubjNodeRenamed:
		return fmt.Sprintf("Preimenovano u „%s“", name)
	case events.SubjNodeDeleted:
		if folder {
			return fmt.Sprintf("Obrisan folder „%s“", name)
		}
		return fmt.Sprintf("Obrisana datoteka „%s“", name)
	case events.SubjVersionUploaded:
		return fmt.Sprintf("Nova verzija %s datoteke „%s“", e.Detail, name)
	case events.SubjFileDownloaded:
		return fmt.Sprintf("Preuzeta datoteka „%s“", name)
	case events.SubjShareCreated:
		who := "korisnikom"
		if e.Detail == "group" {
			who = "grupom"
		}
		return fmt.Sprintf("Podeljeno „%s“ sa %s", name, who)
	case events.SubjShareRevoked:
		return fmt.Sprintf("Opozvano deljenje „%s“", name)
	case events.SubjGroupCreated:
		return fmt.Sprintf("Kreirana grupa „%s“", name)
	case events.SubjGroupDeleted:
		return fmt.Sprintf("Obrisana grupa „%s“", name)
	case events.SubjMemberAdded:
		return fmt.Sprintf("Dodat član u grupu „%s“", name)
	case events.SubjMemberRemoved:
		return fmt.Sprintf("Uklonjen član iz grupe „%s“", name)
	}
	return "Aktivnost"
}
