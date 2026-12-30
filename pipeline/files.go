package pipeline

import (
	"io"
	"os"
	"path/filepath"
)

func withWorkDir[T any](action func(workDir string) (T, error)) (T, error) {
	var zero T
	workDir, err := os.MkdirTemp("", "scanbox-*")
	if err != nil {
		return zero, pipelineErrorf("Could not create temporary directory: %v", err)
	}
	defer os.RemoveAll(workDir)
	return action(workDir)
}

func writeOutput(destination string, data []byte, overwrite bool) error {
	if overwrite {
		return replaceFileAtomic(destination, data)
	}
	return writeNewFile(destination, data)
}

func writeNewFile(destination string, data []byte) error {
	err := writeExclusive(destination, func(writer io.Writer) error {
		_, err := writer.Write(data)
		return err
	})
	if err != nil {
		return pipelineErrorf("Could not write %s: %v", destination, err)
	}
	return nil
}

func replaceFileAtomic(destination string, data []byte) error {
	tempPath, err := writeTempFile(filepath.Dir(destination), data)
	if err != nil {
		return pipelineErrorf("Could not write %s: %v", destination, err)
	}
	if err := os.Rename(tempPath, destination); err != nil {
		os.Remove(tempPath)
		return pipelineErrorf("Could not write %s: %v", destination, err)
	}
	return nil
}

func copyNewFile(source, destination string) error {
	sourceFile, err := os.Open(source)
	if err != nil {
		return pipelineErrorf("Could not write %s: %v", destination, err)
	}
	defer sourceFile.Close()
	err = writeExclusive(destination, func(writer io.Writer) error {
		_, err := io.Copy(writer, sourceFile)
		return err
	})
	if err != nil {
		return pipelineErrorf("Could not write %s: %v", destination, err)
	}
	return nil
}

func writeExclusive(destination string, write func(io.Writer) error) error {
	file, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if err := write(file); err != nil {
		file.Close()
		os.Remove(destination)
		return err
	}
	if err := file.Close(); err != nil {
		os.Remove(destination)
		return err
	}
	return nil
}

func writeTempFile(folder string, data []byte) (string, error) {
	file, err := os.CreateTemp(folder, ".scanbox-*.tmp")
	if err != nil {
		return "", err
	}
	path := file.Name()
	_ = file.Chmod(0o644)
	if _, err := file.Write(data); err != nil {
		file.Close()
		os.Remove(path)
		return "", err
	}
	if err := file.Close(); err != nil {
		os.Remove(path)
		return "", err
	}
	return path, nil
}
