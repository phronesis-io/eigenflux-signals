package main

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

func initializeProcessLifetime() error {
	// The unnamed job and its non-inheritable handle belong only to this launcher.
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return errors.New("launcher process lifetime unavailable")
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		windows.CloseHandle(job)
		return errors.New("launcher process lifetime unavailable")
	}
	// Assign before starting any worker so child creation inherits the job atomically.
	// Windows 8 / Server 2012 and newer support nesting inside a host or runner job.
	if err = windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
		windows.CloseHandle(job)
		return errors.New("launcher process lifetime unavailable")
	}
	// Keep this raw handle open until the OS closes it on process exit, including
	// forced termination. Closing it here or when Run returns would kill ourselves.
	return nil
}
