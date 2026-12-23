package installer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
)

// Disk is a whole disk that Oberon could go on.
type Disk struct {
	// ID stands for this very disk: its serial number, model, size and what
	// is on it. /dev/sda can be another disk after one is unplugged.
	ID   string `json:"id"`
	Path string `json:"path"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	// Kind is "SSD", "hard disk", "USB drive" or "memory card".
	Kind string `json:"kind"`
	// Holds says in words what will be lost.
	Holds []Part `json:"holds"`
	// Windows is there when it looks like Windows starts from this disk.
	Windows bool `json:"windows,omitempty"`
	// No says why this disk can't be used.
	No string `json:"no,omitempty"`
}

// Part is one partition.
type Part struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// minDisk is the smallest disk with room for the system, an update beside it
// and a few apps.
const minDisk = 30_000_000_000

type blockDevice struct {
	Name       string        `json:"name"`
	Path       string        `json:"path"`
	Type       string        `json:"type"`
	Size       int64         `json:"size"`
	Model      string        `json:"model"`
	Vendor     string        `json:"vendor"`
	Serial     string        `json:"serial"`
	WWN        string        `json:"wwn"`
	Tran       string        `json:"tran"`
	ReadOnly   bool          `json:"ro"`
	Removable  bool          `json:"rm"`
	Rotational bool          `json:"rota"`
	FSType     string        `json:"fstype"`
	Label      string        `json:"label"`
	PartType   string        `json:"parttypename"`
	UUID       string        `json:"uuid"`
	Mounts     []*string     `json:"mountpoints"`
	Children   []blockDevice `json:"children"`
}

var lsblk = func(ctx context.Context) ([]byte, error) {
	return exec.CommandContext(ctx, "lsblk", "--json", "--bytes", "--output",
		"NAME,PATH,TYPE,SIZE,MODEL,VENDOR,SERIAL,WWN,TRAN,RO,RM,ROTA,FSTYPE,LABEL,PARTTYPENAME,UUID,MOUNTPOINTS").Output()
}

// Disks lists the disks, also those that can't be used, so that nobody
// wonders where one went. The stick the installer runs from isn't in it.
func Disks(ctx context.Context) ([]Disk, error) {
	out, err := lsblk(ctx)
	if err != nil {
		return nil, fmt.Errorf("list the disks: %w", err)
	}
	return parseDisks(out)
}

func parseDisks(data []byte) ([]Disk, error) {
	var all struct {
		Devices []blockDevice `json:"blockdevices"`
	}
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, fmt.Errorf("list the disks: %w", err)
	}
	disks := []Disk{}
	for _, b := range all.Devices {
		if b.Type != "disk" || b.Size == 0 || hasPrefix(b.Name, "zram", "ram", "fd", "nbd", "loop", "sr", "mtd") || live(b) {
			continue
		}
		disks = append(disks, describe(b))
	}
	return disks, nil
}

func hasPrefix(s string, prefixes ...string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// live reports whether the installer itself runs from this disk.
func live(b blockDevice) bool {
	if b.FSType == "iso9660" {
		return true
	}
	for _, m := range b.Mounts {
		if m != nil && (*m == "/iso" || strings.HasPrefix(*m, "/nix") || *m == "/") {
			return true
		}
	}
	for _, c := range b.Children {
		if live(c) {
			return true
		}
	}
	return false
}

func mounted(b blockDevice) bool {
	for _, m := range b.Mounts {
		if m != nil && *m != "" {
			return true
		}
	}
	for _, c := range b.Children {
		if mounted(c) {
			return true
		}
	}
	return false
}

func describe(b blockDevice) Disk {
	d := Disk{Path: b.Path, Size: b.Size, Holds: []Part{}}
	model := strings.Join(strings.Fields(b.Model), " ")
	vendor := strings.Join(strings.Fields(b.Vendor), " ")
	switch {
	case model == "" && vendor == "0x1af4":
		d.Name = "Virtual disk"
	case model == "":
		d.Name = "Disk without a name"
	case vendor != "" && vendor != "ATA" && vendor != "0x1af4" && !strings.HasPrefix(strings.ToLower(model), strings.ToLower(vendor)):
		d.Name = vendor + " " + model
	default:
		d.Name = model
	}
	switch {
	case strings.HasPrefix(b.Name, "mmcblk") && b.Removable:
		d.Kind = "memory card"
	case b.Tran == "usb":
		d.Kind = "USB drive"
	case b.Rotational:
		d.Kind = "hard disk"
	default:
		d.Kind = "SSD"
	}
	if b.FSType != "" && len(b.Children) == 0 {
		d.Holds = append(d.Holds, Part{partName(b), b.Size})
	}
	for _, c := range b.Children {
		if c.Type != "part" || strings.HasSuffix(c.Name, "boot0") || strings.HasSuffix(c.Name, "boot1") {
			continue
		}
		if c.PartType == "Microsoft reserved" || c.PartType == "Windows recovery environment" {
			d.Windows = true
		}
		d.Holds = append(d.Holds, Part{partName(c), c.Size})
	}
	// A whole disk can be a part of a RAID or of LVM, without partitions.
	// What is on it then sits below it.
	if len(d.Holds) == 0 {
		var walk func(blockDevice)
		walk = func(b blockDevice) {
			if b.FSType != "" && !(b.Type == "disk" && len(b.Children) == 0) {
				d.Holds = append(d.Holds, Part{partName(b), b.Size})
			}
			for _, c := range b.Children {
				walk(c)
			}
		}
		walk(b)
	}
	h := sha256.New()
	fmt.Fprintln(h, b.Serial, b.WWN, b.Model, b.Size, b.UUID)
	for _, c := range b.Children {
		fmt.Fprintln(h, c.Size, c.UUID)
	}
	d.ID = hex.EncodeToString(h.Sum(nil))[:16]
	switch {
	case b.ReadOnly:
		d.No = "It is write-protected."
	case b.Size < minDisk:
		d.No = fmt.Sprintf("It is too small; Oberon needs %d GB.", minDisk/1_000_000_000)
	case mounted(b):
		d.No = "It is in use right now."
	}
	return d
}

// partName says what a partition is, in the words people know it by.
func partName(b blockDevice) string {
	label := strings.TrimSpace(b.Label)
	kind := map[string]string{
		"ntfs": "Windows files", "vfat": "Files", "exfat": "Files", "ext4": "Linux files", "ext3": "Linux files", "ext2": "Linux files",
		"btrfs": "Linux files", "xfs": "Linux files", "f2fs": "Linux files", "zfs_member": "Linux files", "LVM2_member": "Linux files",
		"linux_raid_member": "Part of a RAID", "crypto_LUKS": "Encrypted files", "BitLocker": "Encrypted Windows files",
		"apfs": "Mac files", "hfsplus": "Mac files", "swap": "Linux swap space", "iso9660": "A disc image",
	}[b.FSType]
	switch {
	case b.PartType == "EFI System":
		kind = "Startup files"
	case b.PartType == "Windows recovery environment":
		kind = "Windows recovery"
	case b.PartType == "Microsoft reserved":
		kind = "Reserved by Windows"
	case kind == "" && b.FSType != "":
		kind = "Files (" + b.FSType + ")"
	case kind == "":
		kind = "Unknown contents"
	}
	if label != "" && b.PartType != "EFI System" {
		return kind + " “" + label + "”"
	}
	return kind
}
