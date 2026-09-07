package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"

	"ondaire/internal/firmware"
	"ondaire/internal/nodemgmt"
)

// handleFirmwareImage serves a cached image to a NODE, over plain HTTP on the LAN.
//
// This is the hop that deliberately has no TLS. The node has 4 MB of flash and no
// certificate bundle; the master has already fetched this image over HTTPS with
// certificate validation and verified its SHA-256, and the node verifies the same
// digest again over what it receives. So the bytes are protected by the digest at
// both ends, and the only thing plain HTTP costs is confidentiality of a firmware
// image that is published publicly anyway.
//
// Registered before the SPA catch-all, or it would be swallowed by it.
func (s *Server) handleFirmwareImage(c echo.Context) error {
	board := c.Param("board")
	version := strings.TrimSuffix(c.Param("version"), ".bin")
	if s.cfg.Firmware == nil {
		return c.JSON(http.StatusNotFound, errorBody("no firmware store"))
	}
	rc, im, err := s.cfg.Firmware.Open(board, version)
	if err != nil {
		if errors.Is(err, firmware.ErrUnknownImage) {
			return c.JSON(http.StatusNotFound, errorBody("no such firmware image"))
		}
		return c.JSON(http.StatusInternalServerError, errorBody(err.Error()))
	}
	defer rc.Close()
	c.Response().Header().Set("X-Ondaire-Firmware-SHA256", im.SHA256)
	return c.Stream(http.StatusOK, "application/octet-stream", rc)
}

// firmwareListResp is what the operator interface shows: everything installable,
// per board, with provenance so a locally-built image is never mistaken for a
// published release.
type firmwareListResp struct {
	Cached     []firmware.Image     `json:"cached"`
	Available  []firmware.Available `json:"available"`
	CatalogErr string               `json:"catalogError,omitempty"`
}

func errorBody(msg string) map[string]any { return map[string]any{"error": msg} }

// updateReq is the operator's request: one node, one version, and that node's
// credential — which the master uses for this request and does not keep.
type updateReq struct {
	NodeID     string `json:"nodeId"`
	Version    string `json:"version"`
	Credential string `json:"credential"`
}

// updateResp reports what the node said. Every outcome is named, because "failed"
// covers four situations with four different next steps: wait a minute, fix the
// catalog, retype the password, or go and look at the speaker.
type updateResp struct {
	State string `json:"state"`
	Note  string `json:"note,omitempty"`
}

// describeNodeError turns a nodemgmt error into an operator-facing outcome.
func describeNodeError(err error) (int, updateResp) {
	switch {
	case errors.Is(err, nodemgmt.ErrUnauthorized):
		return http.StatusForbidden, updateResp{
			State: "unauthenticated",
			Note:  "the node rejected that credential",
		}
	case errors.Is(err, nodemgmt.ErrNoCredential):
		return http.StatusBadRequest, updateResp{
			State: "credential-required",
			Note:  "this node's management password is needed to install firmware",
		}
	case errors.Is(err, nodemgmt.ErrNoCredentialOnNode):
		return http.StatusConflict, updateResp{
			State: "no-credential-on-node",
			Note: "this speaker has no management password set, so it cannot take " +
				"firmware over the network — set one over USB or its setup portal",
		}
	case errors.Is(err, nodemgmt.ErrNoManagementAPI):
		return http.StatusConflict, updateResp{
			State: "not-updatable",
			Note:  "this speaker's firmware predates over-the-air updates",
		}
	default:
		return http.StatusBadGateway, updateResp{State: "failed", Note: err.Error()}
	}
}

// handleFirmwareList reports what could be installed: what is cached, what the
// catalog offers, and — when the catalog could not be read — why, without hiding the
// cached images that are still perfectly installable.
func (s *Server) handleFirmwareList(c echo.Context) error {
	if s.cfg.Firmware == nil {
		return c.JSON(http.StatusNotFound, errorBody("no firmware store on this master"))
	}
	board := c.QueryParam("board")
	resp := firmwareListResp{Cached: s.cfg.Firmware.Cached()}
	if board != "" {
		resp.Available = s.cfg.Firmware.AvailableFor(board)
	}
	if err := s.cfg.Firmware.LastError(); err != nil {
		resp.CatalogErr = err.Error()
	}
	return c.JSON(http.StatusOK, resp)
}

// handleFirmwareUpload takes an operator-supplied image for one board. The version
// is read from the image itself, so an upload cannot claim to be a version it is not.
func (s *Server) handleFirmwareUpload(c echo.Context) error {
	if s.cfg.Firmware == nil {
		return c.JSON(http.StatusNotFound, errorBody("no firmware store on this master"))
	}
	board := c.QueryParam("board")
	if board == "" {
		return c.JSON(http.StatusBadRequest, errorBody("board is required"))
	}
	im, err := s.cfg.Firmware.Upload(board, c.Request().Body)
	if err != nil {
		return c.JSON(http.StatusBadRequest, errorBody(err.Error()))
	}
	return c.JSON(http.StatusOK, im)
}
