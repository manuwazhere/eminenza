//go:build spikeprobe

package embedded

// With the probes, an explicit TORRENT_STORAGE_DEFAULT_FILE_IO=mmap opens
// the file storage with mmap (probeMmap): mmapprobe, memprobe and the others
// compare the two file storages.
func init() { probeAllowsMmap = true }
