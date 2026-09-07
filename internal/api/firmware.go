package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"

	"ondaire/internal/contracts"
	"ondaire/internal/firmware"
	"ondaire/internal/id"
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

// The upload route, named once so the router and the body-limit exemption cannot
// drift apart — a mismatch would show up as uploads failing at exactly 8 MiB, which
// is a miserable thing to debug.
const (
	firmwareUploadRoute = "/firmware/upload"
	firmwareUploadPath  = "/api" + firmwareUploadRoute
)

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

// handlePlaybackUpdate installs firmware on exactly one node.
//
// One node per request, by decision: an update reboots a speaker, and that is a
// per-room call rather than something to do to a house at once. So there is no
// sequencing machinery here and no fleet-wide button — which is also what keeps the
// no-credential-store rule from being a nuisance (one node, one password, one action
// the operator already chose).
func (s *Server) handlePlaybackUpdate(c echo.Context) error {
	if s.cfg.Firmware == nil || s.cfg.NodeMgmt == nil {
		return c.JSON(http.StatusNotFound, errorBody("this master cannot install firmware"))
	}
	var req updateReq
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, errorBody("bad request"))
	}

	node, ok := s.findNode(req.NodeID)
	if !ok {
		return c.JSON(http.StatusNotFound, errorBody("no such node"))
	}

	// Eligibility, before anything is downloaded or sent. Each of these is a
	// different conversation with the operator, so each says which it is.
	switch {
	case !node.OTA:
		return c.JSON(http.StatusConflict, updateResp{
			State: "not-updatable",
			Note: "this speaker's firmware does not support over-the-air updates — " +
				"it needs one USB flash, and can be updated over the network after that",
		})
	case node.Board == "":
		return c.JSON(http.StatusConflict, updateResp{
			State: "not-updatable",
			Note:  "this speaker does not report which board it is, so no image can be chosen for it",
		})
	case node.MgmtPort == 0:
		return c.JSON(http.StatusConflict, updateResp{
			State: "not-updatable",
			Note:  "this speaker exposes no management API",
		})
	case req.Credential == "":
		return c.JSON(http.StatusBadRequest, updateResp{
			State: "credential-required",
			Note:  "this speaker's management password is needed to install firmware",
		})
	}

	addr := nodeAddr(node)
	if addr == "" {
		return c.JSON(http.StatusConflict, updateResp{State: "failed", Note: "no address for this node"})
	}

	// Fetch and verify the image here, once, before ordering anything. The node's
	// own hop is plain HTTP, so this is where certificate validation and the digest
	// check happen — and doing it first means a catalog problem surfaces as "could
	// not get the image" rather than as a speaker stuck mid-update.
	im, err := s.cfg.Firmware.Ensure(c.Request().Context(), node.Board, req.Version)
	if err != nil {
		return c.JSON(http.StatusBadGateway, updateResp{State: "failed", Note: err.Error()})
	}

	// Where the node should fetch it from: this master, on the LAN.
	base := s.cfg.FirmwareBaseURL
	if base == "" {
		return c.JSON(http.StatusConflict, updateResp{
			State: "failed",
			Note:  "this master does not know its own address to serve firmware from",
		})
	}
	order := nodemgmt.UpdateOrder{
		URL:    strings.TrimRight(base, "/") + "/firmware/" + im.Board + "/" + im.Version + ".bin",
		SHA256: im.SHA256,
		Size:   im.Size,
		Board:  im.Board,
	}

	res, err := s.cfg.NodeMgmt.Update(c.Request().Context(),
		nodemgmt.Target{Addr: addr, Port: node.MgmtPort}, req.Credential, order)
	if err != nil {
		code, body := describeNodeError(err)
		return c.JSON(code, body)
	}
	if !res.OK {
		return c.JSON(http.StatusConflict, updateResp{State: res.State, Note: res.Err})
	}
	return c.JSON(http.StatusOK, updateResp{State: res.State})
}

// findNode resolves a 32-hex node id to its record in the current snapshot.
func (s *Server) findNode(nodeID string) (contracts.NodeView, bool) {
	pid, err := id.Parse(nodeID)
	if err != nil {
		return contracts.NodeView{}, false
	}
	for _, n := range s.cfg.Cluster.Snapshot().Nodes {
		if n.ID == pid {
			return n, true
		}
	}
	return contracts.NodeView{}, false
}

// nodeAddr picks the address to reach a node on, from the CIDRs it advertises.
func nodeAddr(n contracts.NodeView) string {
	for _, cidr := range n.Addrs {
		if host, _, ok := strings.Cut(cidr, "/"); ok && host != "" {
			return host
		}
	}
	return ""
}
