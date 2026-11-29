# OpenPocket Testing Documentation

## 📚 Documentation Index

### 🤖 Automated Testing

- **[Maestro CI Deployment Guide](MAESTRO-CI-DEPLOYMENT-GUIDE.md)** ⭐ **NEW**
  - Complete guide for GitHub Actions E2E testing setup
  - Troubleshooting common CI issues (28 iterations of debugging)
  - Environment variable-based auto-login solution
  - Performance metrics and maintenance guide

- **[Auto Recording Test Guide](auto-recording-test-guide.md)**
  - Automated recording functionality testing
  - VAD and Paraformer integration validation

### 📱 Manual Testing

- **[Cicada Phase A Manual Test Guide](cicada-phase-a-manual-test-guide.md)**
  - Real-time transcription and translation testing
  - Device-specific setup (vivo V2436A)

- **[Cicada Phase A Quickstart](cicada-phase-a-quickstart.md)**
  - Quick start guide for Cicada integration testing

### 📊 Integration & Completion Reports

- **[ACC Integration Report (2026-11-18)](ACC-INTEGRATION-REPORT-2026-11-18.md)**
  - ACC multi-agent task management integration status
  - 95% completion, A1/A2 pending network restoration

- **[Recording E2E Test Report (2026-11-18)](RECORDING-E2E-TEST-REPORT-2026-11-18.md)**
  - End-to-end recording functionality validation
  - 5/5 tests passing with zipformer model

- **[Integration Test Report (2026-11-18)](INTEGRATION-TEST-REPORT-2026-11-18.md)**
  - System integration testing comprehensive report

- **[Final Summary (2026-11-18)](FINAL-SUMMARY-2026-11-18.md)**
  - Project completion summary and delivery status

- **[Final Status (2026-11-18)](FINAL-STATUS-2026-11-18.md)**
  - Overall project status and metrics

- **[Completion Audit (2026-11-18)](COMPLETION-AUDIT-2026-11-18.md)**
  - Code quality audit and completion verification

## 🔗 Related Documentation

- **Backend Testing**: `backend/internal/server/*_test.go`
- **Frontend Testing**: `frontend/src/**/*.spec.ts`
- **E2E Flows**: `.maestro/*.yaml`
- **Test Scripts**: `scripts/test-*.sh`

## 🎯 Quick Links by Task

### Setting Up CI/CD
→ Start with [Maestro CI Deployment Guide](MAESTRO-CI-DEPLOYMENT-GUIDE.md)

### Debugging Failed CI Tests
→ See [Troubleshooting Guide](MAESTRO-CI-DEPLOYMENT-GUIDE.md#-troubleshooting-guide)

### Manual Device Testing
→ See [Cicada Phase A Manual Test Guide](cicada-phase-a-manual-test-guide.md)

### Reviewing Test Coverage
→ See completion reports (2026-11-18 series)

## 📞 Support

For testing-related questions:
1. Check relevant guide above
2. Review memory documentation in `.zcode/cli/memories/`
3. Consult `maestro-ci-e2e-lessons.md` for CI-specific issues

---

**Last Updated**: 2026-11-29  
**Maintainer**: OpenPocket Team
