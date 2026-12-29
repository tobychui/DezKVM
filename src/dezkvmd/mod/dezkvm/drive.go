package dezkvm

/*
	drive.go - the USB drive of a port unit

	The drive is plugged either into this host or into the remote computer. It
	is found by its USB position behind the unit's hub and never by its
	partition table ID, which is the same on two drives that hold the same
	image.

	Only one thing works on the drive at a time: mounting, switching sides,
	formatting, writing an image or copying files (see transfer.go). Whatever
	comes second is refused, only copies wait for each other. Uploads can come
	at any time, but nobody takes the drive away from them (see uploads.go).

	What needs root is done by mod/roothelper.
*/

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"imuslab.com/dezkvm/dezkvmd/mod/dezkvm/storage"
	"imuslab.com/dezkvm/dezkvmd/mod/jobs"
	"imuslab.com/dezkvm/dezkvmd/mod/kvmaux"
	"imuslab.com/dezkvm/dezkvmd/mod/roothelper"
	"imuslab.com/dezkvm/dezkvmd/mod/settings"
	"imuslab.com/dezkvm/dezkvmd/mod/upload"
	"imuslab.com/dezkvm/dezkvmd/mod/usbtree"
	"imuslab.com/dezkvm/dezkvmd/mod/winusb"
)

const (
	jobMount  = "getting the drive ready"
	jobSwitch = "switching the drive"
	jobFormat = "formatting the drive"
	jobImage  = "writing an image"
	jobEject  = "unmounting the drive"

	// driveAppearTimeout bounds the wait for the USB drive after switching it
	// to this host. It usually takes about 6 seconds.
	driveAppearTimeout = 20 * time.Second
	// driveMissingAfter is when a drive that should be here is reported
	driveMissingAfter = 30 * time.Second
	// shortJobWait is how long a request waits for the drive to be mounted
	shortJobWait = 10 * time.Second
)

// errDriveBusy says what else is using the drive.
type errDriveBusy struct{ job string }

func (e errDriveBusy) Error() string { return "dezkvmd is still " + e.job + ", try again later" }

// IsDriveBusy reports whether something else is using the drive.
func IsDriveBusy(err error) bool {
	return errors.As(err, new(errDriveBusy)) || errors.Is(err, errReceiving)
}

// IsDriveAway reports whether this host cannot use the drive right now.
func IsDriveAway(err error) bool {
	return errors.Is(err, errDriveNotHere) || errors.Is(err, errMassStorageNotMounted)
}

var (
	errMassStorageNotMounted = errors.New("the USB drive is not mounted")
	errDriveNotHere          = errors.New("the USB drive is not connected to this host, switch it to the KVM side first")
)

// takeDrive reserves the drive for a job. Call the returned function when it
// is done.
func (i *UsbKvmDeviceInstance) takeDrive(job string) (func(), error) {
	timeout := time.After(shortJobWait)
	for {
		select {
		case i.driveSlot <- struct{}{}:
			return i.driveTaken(job), nil
		default:
		}
		i.mu.Lock()
		current := i.driveJob
		i.mu.Unlock()
		if current != "" && current != jobMount && current != jobEject {
			return nil, errDriveBusy{current}
		}
		select {
		case <-timeout:
			return nil, errDriveBusy{current}
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func (i *UsbKvmDeviceInstance) driveTaken(job string) func() {
	i.setDriveJob(job)
	return func() {
		i.setDriveJob("")
		<-i.driveSlot
		i.wakeDrive() // it may have been unplugged meanwhile
	}
}

func (i *UsbKvmDeviceInstance) setDriveJob(job string) {
	i.mu.Lock()
	i.driveJob = job
	i.mu.Unlock()
	i.changed()
}

func (i *UsbKvmDeviceInstance) wakeDrive() {
	select {
	case i.driveWake <- struct{}{}:
	default:
	}
}

// runDrive mounts the drive when it arrives and cleans up when it left.
func (i *UsbKvmDeviceInstance) runDrive(ctx context.Context) {
	for {
		if i.driveNeedsWork() {
			select {
			case i.driveSlot <- struct{}{}:
				release := i.driveTaken(jobMount)
				i.syncDrive()
				release()
			case <-ctx.Done():
			}
		}
		select {
		case <-ctx.Done():
			i.driveSlot <- struct{}{} // wait for a running job
			i.endUploads(errRestart)
			if err := i.unmountDrive(); err != nil && !errors.Is(err, errMassStorageNotMounted) {
				log.Printf("Port %s: unmounting the USB drive failed: %v\n", i.uuid, err)
			}
			<-i.driveSlot
			return
		case <-i.driveWake:
		}
	}
}

func (i *UsbKvmDeviceInstance) driveNeedsWork() bool {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.driveGen != i.diskLocked().Gen
}

// syncDrive brings the mount in line with what is plugged in. The caller has
// taken the drive.
func (i *UsbKvmDeviceInstance) syncDrive() {
	i.mu.Lock()
	disk, plugged := i.diskLocked(), i.devices.Disk
	gen, mountPoint := i.driveGen, i.mountPoint
	i.mu.Unlock()
	if gen == disk.Gen {
		return
	}
	if mountPoint != "" && plugged.Gen == gen {
		// Only switched off in the settings, so write everything to it first
		log.Printf("Port %s: the USB drive is not used any more\n", i.uuid)
		i.endUploads(upload.ErrAway)
		if err := i.unmountDisk(plugged.Name); err != nil {
			log.Printf("Port %s: unmounting the USB drive failed: %v\n", i.uuid, err)
			i.forgetMount()
		}
	} else if mountPoint != "" {
		// Its drive is gone, so a normal unmount would fail
		log.Printf("Port %s: the USB drive left while it was mounted\n", i.uuid)
		i.endUploads(upload.ErrAway)
		i.forgetMount()
	}
	i.mu.Lock()
	i.driveGen, i.driveID, i.mountPoint, i.driveProblem = disk.Gen, "", "", ""
	i.mu.Unlock()
	if disk.Name != "" {
		i.mountDrive(disk)
	}
	i.changed()
}

// mountDrive mounts the first partition of the drive, or the drive itself if
// it has none. The caller has taken the drive.
func (i *UsbKvmDeviceInstance) mountDrive(disk usbtree.Node) {
	// udev creates the partition nodes a moment after the disk
	_ = exec.Command("udevadm", "settle", "--timeout=5").Run()
	id, _ := storage.GetPTUUIDFromDevicePath(disk.Name)
	mountPoint, err := i.parent.option.Root.Mount(disk.Name, i.uuid)
	problem := ""
	if errors.Is(err, roothelper.ErrNotRunning) {
		problem = roothelper.ErrNotRunning.Error()
	} else if err != nil {
		problem = "the USB drive cannot be opened here, it may need to be formatted"
	}
	if err != nil {
		log.Printf("Port %s: mounting the USB drive %s failed: %v\n", i.uuid, disk.Name, err)
	} else {
		log.Printf("Port %s: USB drive %s mounted at %s\n", i.uuid, disk.Name, mountPoint)
	}
	i.mu.Lock()
	i.driveGen, i.driveID, i.mountPoint, i.driveProblem = disk.Gen, id, mountPoint, problem
	i.mu.Unlock()
}

// forgetMount cleans up after a drive that is gone.
func (i *UsbKvmDeviceInstance) forgetMount() {
	if err := i.parent.option.Root.Forget(i.uuid); err != nil {
		log.Printf("Port %s: cleaning up after the USB drive failed: %v\n", i.uuid, err)
	}
}

// unmountDrive unmounts the drive. The caller has taken it.
func (i *UsbKvmDeviceInstance) unmountDrive() error {
	i.uploadsMu.Lock() // no upload may start until this is done
	defer i.uploadsMu.Unlock()
	i.mu.Lock()
	mountPoint, disk := i.mountPoint, i.diskLocked()
	gone := disk.Name == "" || disk.Gen != i.driveGen
	i.mu.Unlock()
	if mountPoint == "" {
		return errMassStorageNotMounted
	}
	if !gone && i.uploads != nil && i.uploads.Busy() {
		return errReceiving
	}
	i.closeUploads(upload.ErrAway)
	if gone {
		i.forgetMount()
	} else if err := i.unmountDisk(disk.Name); err != nil {
		return err
	}
	i.mu.Lock()
	i.mountPoint = ""
	i.mu.Unlock()
	return nil
}

// unmountDisk tries more than once: a file that somebody looks at is open for
// some milliseconds every now and then, see storage.ViewFile.
func (i *UsbKvmDeviceInstance) unmountDisk(name string) (err error) {
	for try := range 4 {
		time.Sleep(time.Duration(try) * 150 * time.Millisecond)
		if err = i.parent.option.Root.Unmount(name); err == nil || errors.Is(err, roothelper.ErrNotRunning) {
			break
		}
	}
	return err
}

// leaveDrive is unmountDrive for whatever needs the drive for itself. It is
// fine if the drive was not mounted.
func (i *UsbKvmDeviceInstance) leaveDrive() error {
	err := i.unmountDrive()
	switch {
	case errors.Is(err, errMassStorageNotMounted):
		return nil
	case err != nil && !errors.Is(err, errReceiving):
		return fmt.Errorf("the USB drive cannot be unmounted, a file may still be open: %w", err)
	}
	return err
}

// UnmountMassStorage unmounts the drive so it can be taken out.
func (i *UsbKvmDeviceInstance) UnmountMassStorage() error {
	release, err := i.takeFromUploads(jobEject)
	if err != nil {
		return err
	}
	defer release()
	return i.unmountDrive()
}

// SwitchDrive moves the USB drive to this host or to the remote computer.
func (i *UsbKvmDeviceInstance) SwitchDrive(toKVM bool) error {
	if err := i.needs(settings.Drive); err != nil {
		return err
	}
	aux, err := i.auxController()
	if err != nil {
		return err
	}
	take := i.takeFromUploads
	if toKVM {
		take = i.takeDrive // nothing arrives, or it is here already
	}
	release, err := take(jobSwitch)
	if err != nil {
		return err
	}
	defer release()

	status, err := aux.GetStatus()
	if err != nil {
		return err
	}
	if toKVM {
		if status.USBSide != kvmaux.USB_MASS_STORAGE_KVM {
			i.noteCause(usbtree.DriveSwitch)
			if err := aux.SwitchUSBToKVM(); err != nil {
				return err
			}
			i.refreshAux(aux)
		}
		disk, err := i.waitForDisk()
		if err != nil {
			return err
		}
		if _, mounted := i.drivePath(); !mounted {
			i.mountDrive(disk)
		}
		return nil
	}

	if status.USBSide == kvmaux.USB_MASS_STORAGE_REMOTE {
		return nil
	}
	if err := i.leaveDrive(); err != nil {
		return err
	}
	time.Sleep(2 * time.Second) // let the drive write its own cache
	i.noteCause(usbtree.DriveSwitch)
	if err := aux.SwitchUSBToRemote(); err != nil {
		return err
	}
	i.refreshAux(aux)
	return nil
}

// waitForDisk waits until the drive is plugged into this host.
func (i *UsbKvmDeviceInstance) waitForDisk() (usbtree.Node, error) {
	deadline := time.Now().Add(driveAppearTimeout)
	for {
		i.mu.Lock()
		disk := i.diskLocked()
		i.mu.Unlock()
		if disk.Name != "" {
			return disk, nil
		}
		if time.Now().After(deadline) {
			return usbtree.Node{}, errors.New("the USB drive did not show up on this host")
		}
		i.parent.Rescan()
		time.Sleep(500 * time.Millisecond)
	}
}

// drivePath returns where the drive is mounted.
func (i *UsbKvmDeviceInstance) drivePath() (string, bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.mountPoint == "" || i.driveGen != i.diskLocked().Gen {
		return "", false
	}
	return i.mountPoint, true
}

// GetMassStorageMountPoint returns the folder with the files of the drive.
func (i *UsbKvmDeviceInstance) GetMassStorageMountPoint() (string, error) {
	if err := i.needs(settings.Drive); err != nil {
		return "", err
	}
	if path, mounted := i.drivePath(); mounted {
		return path, nil
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	switch {
	case i.diskLocked().Name == "":
		return "", errDriveNotHere
	case i.driveProblem != "":
		return "", errors.New(i.driveProblem)
	}
	return "", errMassStorageNotMounted
}

// GetMassStoragePath returns the device node of the drive, e.g. /dev/sda.
func (i *UsbKvmDeviceInstance) GetMassStoragePath() (string, error) {
	if err := i.needs(settings.Drive); err != nil {
		return "", err
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.diskLocked().Name == "" {
		return "", errDriveNotHere
	}
	return i.diskLocked().Name, nil
}

// MassStorageUUID returns the partition table ID of the drive. The preview
// cache is sorted by it.
func (i *UsbKvmDeviceInstance) MassStorageUUID() string {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.driveID
}

// FormatDrive erases the drive. The caller checked the layout with a preview.
func (i *UsbKvmDeviceInstance) FormatDrive(partTable string, specs []storage.PartitionSpec) error {
	release, err := i.takeFromUploads(jobFormat)
	if err != nil {
		return err
	}
	defer release()
	disk, err := i.diskNode()
	if err != nil {
		return err
	}
	if err := i.leaveDrive(); err != nil {
		return err
	}
	err = i.parent.option.Root.Format(disk.Name, partTable, specs)
	i.mountDrive(disk) // also after a failure, so the old files can be reached
	return err
}

func (i *UsbKvmDeviceInstance) diskNode() (usbtree.Node, error) {
	if err := i.needs(settings.Drive); err != nil {
		return usbtree.Node{}, err
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.diskLocked().Name == "" {
		return usbtree.Node{}, errDriveNotHere
	}
	return i.diskLocked(), nil
}

// WriteImage writes an image to the drive as a job and mounts what it
// contains. The drive is taken before this returns. size is 0 if it is not
// known. ended is called when src is not needed any more.
func (i *UsbKvmDeviceInstance) WriteImage(name string, size int64, src io.Reader, user string, ended func()) (*jobs.Job, error) {
	release, err := i.takeFromUploads(jobImage)
	if err != nil {
		return nil, err
	}
	disk, dev, err := i.prepareForImage(size)
	if err != nil {
		release()
		return nil, err
	}
	o := jobs.Options{Kind: jobs.Image, Title: name, Ports: []string{i.uuid}, User: user, Total: size}
	return i.parent.option.Jobs.Start(o, func(ctx context.Context, j *jobs.Job) error {
		defer release()
		defer ended()
		kind, err := storage.WriteImage(ctx, dev, src, j)
		if closeErr := dev.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			log.Printf("Port %s: writing an image to %s failed: %v\n", i.uuid, disk.Name, err)
		} else {
			log.Printf("Port %s: image written to %s (%s)\n", i.uuid, disk.Name, kind)
			if kind == winusb.Windows {
				j.Update(func(v *jobs.View) { v.Message = "Windows Setup starts from it in UEFI mode" })
			}
		}
		if err := i.parent.option.Root.Rescan(disk.Name); err != nil {
			log.Printf("Port %s: looking for the partitions of the image failed: %v\n", i.uuid, err)
		}
		i.mountDrive(disk) // not every image can be opened here, that is normal
		return err
	}), nil
}

// WriteStoredImage starts to write a file of the image library to the drive.
func (i *UsbKvmDeviceInstance) WriteStoredImage(name, user string) (*jobs.Job, error) {
	file, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	job, err := i.WriteImage(filepath.Base(name), info.Size(), file, user, func() { file.Close() })
	if err != nil {
		file.Close()
	}
	return job, err
}

// prepareForImage checks that the image fits, unmounts the drive and opens it.
// The caller has taken it.
func (i *UsbKvmDeviceInstance) prepareForImage(size int64) (usbtree.Node, *os.File, error) {
	disk, err := i.diskNode()
	if err != nil {
		return disk, nil, err
	}
	if err := validateImageFitsDisk(disk.Name, size); err != nil {
		return disk, nil, err
	}
	if err := i.leaveDrive(); err != nil {
		return disk, nil, err
	}
	dev, err := i.parent.option.Root.OpenDisk(disk.Name)
	if err != nil {
		i.mountDrive(disk)
	}
	return disk, dev, err
}
