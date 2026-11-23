package usecase

import (
	"errors"
	"fmt"
	"log"
	"strings"
	"super-app-chonburi-go/internal/domain"
	"super-app-chonburi-go/pkg/jwtutil"
	"super-app-chonburi-go/pkg/mail"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type authUseCase struct {
	adminRepo   domain.AdminRepository
	rtRepo      domain.AdminRefreshTokenRepository
	mailSender  mail.EmailSender
	frontendURL string
}

func NewAuthUseCase(adminRepo domain.AdminRepository, rtRepo domain.AdminRefreshTokenRepository, mailSender mail.EmailSender, frontendURL string) domain.AuthUseCase {
	return &authUseCase{
		adminRepo:   adminRepo,
		rtRepo:      rtRepo,
		mailSender:  mailSender,
		frontendURL: frontendURL,
	}
}

func (u *authUseCase) Login(email, password string) (string, string, domain.User, error) {
	admin, err := u.adminRepo.GetByEmail(email)
	if err != nil {
		return "", "", nil, errors.New("user not found")
	}

	if admin == nil {
		return "", "", nil, errors.New("user not found")
	}

	if err := bcrypt.CompareHashAndPassword([]byte(admin.PasswordHash), []byte(password)); err != nil {
		return "", "", nil, errors.New("invalid credentials")
	}

	token, err := jwtutil.GenerateToken(admin)
	if err != nil {
		return "", "", nil, err
	}

	refreshToken := domain.NewUUID()
	rt := &domain.AdminRefreshToken{
		ID:          domain.NewUUID(),
		Token:       refreshToken,
		ExpiryTime:  time.Now().Add(7 * 24 * time.Hour),
		AdminUserId: admin.ID,
		CreatedBy:   admin.ID,
		UpdatedBy:   admin.ID,
		CreatedDate: time.Now(),
		UpdatedDate: time.Now(),
	}

	if err := u.rtRepo.Create(rt); err != nil {
		return "", "", nil, err
	}

	return token, refreshToken, admin, nil
}

func (u *authUseCase) RefreshToken(token string) (string, string, domain.User, error) {
	rt, err := u.rtRepo.GetByToken(token)
	if err != nil {
		return "", "", nil, errors.New("invalid refresh token")
	}

	if time.Now().After(rt.ExpiryTime) {
		_ = u.rtRepo.DeleteByToken(token)
		return "", "", nil, errors.New("refresh token expired")
	}

	admin, err := u.adminRepo.GetByID(rt.AdminUserId)
	if err != nil {
		return "", "", nil, err
	}

	newAccessToken, err := jwtutil.GenerateToken(admin)
	if err != nil {
		return "", "", nil, err
	}

	return newAccessToken, token, admin, nil
}

func (u *authUseCase) Logout(token string) error {
	return u.rtRepo.DeleteByToken(token)
}

func (u *authUseCase) Me(id string) (*domain.Admin, []string, error) {
	admin, err := u.adminRepo.GetByID(id)
	if err != nil {
		return nil, nil, err
	}

	permissions := jwtutil.ResolveAdminPermissions(admin)
	return admin, permissions, nil
}

func (u *authUseCase) ForgotPassword(email string) error {
	admin, err := u.adminRepo.GetByEmail(email)
	if err != nil || admin == nil {
		return errors.New("ไม่พบบัญชีผู้ใช้งานที่ผูกกับอีเมลนี้ในระบบ")
	}

	resetToken := domain.NewUUID()
	if err := u.adminRepo.UpdateFields(admin.ID, map[string]interface{}{
		"verify_forgot_password_token": resetToken,
		"updated_date":                 time.Now(),
	}); err != nil {
		return errors.New("เกิดข้อผิดพลาดในการสร้างคำขอรีเซ็ตรหัสผ่าน กรุณาลองใหม่อีกครั้ง")
	}

	if u.mailSender != nil {
		go func(targetEmail, name, lastName, token string) {
			resetLink := fmt.Sprintf("%s/reset-password?token=%s&type=reset", u.frontendURL, token)
			subject := "คำขอรีเซ็ตรหัสผ่านระบบ อบจ. ชลบุรี (Chonburi PAO Connext)"
			body := fmt.Sprintf(`
			<div style="font-family: 'Prompt', 'Segoe UI', Arial, sans-serif; background-color: #f1f5f9; padding: 40px 15px;">
				<div style="max-width: 540px; margin: 0 auto; background: #ffffff; border-radius: 16px; overflow: hidden; box-shadow: 0 4px 20px rgba(0,0,0,0.06); border: 1px solid #e2e8f0;">
					<div style="background: linear-gradient(135deg, #091e3a 0%%, #0077b6 50%%, #00a5d6 100%%); padding: 36px 24px 28px; text-align: center;">
						<img src="https://cpao-connext.chon.go.th/images/pao_shark_icon.png" alt="Chonburi PAO Connext Logo" width="68" height="68" style="display: block; margin: 0 auto 12px; border-radius: 16px; border: 2px solid rgba(255,255,255,0.25); background: rgba(255,255,255,0.1); object-fit: contain;" />
						<h1 style="color: #ffffff; margin: 0; font-size: 22px; font-weight: 700; letter-spacing: -0.3px;">องค์การบริหารส่วนจังหวัดชลบุรี</h1>
						<p style="color: #bae6fd; margin: 6px 0 0 0; font-size: 14px; font-weight: 500;">ระบบศูนย์กลางบริหารจัดการ Chonburi PAO Connext</p>
					</div>
					<div style="padding: 32px 28px;">
						<h2 style="color: #1e293b; font-size: 18px; margin-top: 0; margin-bottom: 16px;">เรียน คุณ %s %s,</h2>
						<p style="color: #475569; font-size: 15px; line-height: 1.6; margin-bottom: 24px;">
							เราได้รับคำขอรีเซ็ตรหัสผ่านสำหรับบัญชีผู้ใช้งานของคุณในระบบ <strong>Chonburi PAO Connext</strong> หากคุณเป็นผู้ส่งคำขอนี้ กรุณากดปุ่มด้านล่างเพื่อตั้งรหัสผ่านใหม่
						</p>
						<table role="presentation" border="0" cellpadding="0" cellspacing="0" style="margin: 32px auto;">
							<tr>
								<td align="center" style="border-radius: 30px; background: linear-gradient(135deg, #00A5D6 0%%, #0284c7 100%%); box-shadow: 0 4px 14px rgba(0,165,214,0.4);">
									<a href="%s" target="_blank" rel="noopener noreferrer" style="display: inline-block; padding: 15px 36px; font-family: 'Prompt', 'Segoe UI', Arial, sans-serif; font-size: 15px; font-weight: 700; color: #ffffff; text-decoration: none; border-radius: 30px; letter-spacing: 0.3px;">
										รีเซ็ตรหัสผ่านใหม่
									</a>
								</td>
							</tr>
						</table>
						<p style="color: #64748b; font-size: 13px; line-height: 1.5; margin-bottom: 8px;">
							หรือแตะ/คลิกลิงก์ด้านล่างเพื่อเปิดในเบราว์เซอร์:
						</p>
						<div style="background: #f8fafc; border: 1px solid #e2e8f0; border-radius: 10px; padding: 12px 14px; word-break: break-all;">
							<a href="%s" target="_blank" rel="noopener noreferrer" style="color: #0284c7; font-size: 13px; text-decoration: underline; line-height: 1.5; font-family: monospace;">
								%s
							</a>
						</div>
						<div style="margin-top: 28px; padding-top: 20px; border-top: 1px solid #f1f5f9; text-align: center;">
							<p style="color: #94a3b8; font-size: 12px; margin: 0;">
								* หากคุณไม่ได้เป็นผู้ส่งคำขอนี้ สามารถเพิกเฉยต่ออีเมลฉบับนี้ได้ (ลิงก์มีอายุ 24 ชั่วโมง)
							</p>
						</div>
					</div>
				</div>
			</div>
			`, name, lastName, resetLink, resetLink, resetLink)

			if err := u.mailSender.SendHTML([]string{targetEmail}, subject, body); err != nil {
				log.Printf("⚠️ [Mail Error] Failed to send forgot password email to %s: %v", targetEmail, err)
			} else {
				log.Printf("📧 [Mail Success] Forgot password email sent to %s", targetEmail)
			}
		}(admin.Email, admin.Name, admin.LastName, resetToken)
	}

	return nil
}

func (u *authUseCase) VerifyToken(token, tokenType string) (*domain.Admin, error) {
	if token == "" {
		return nil, errors.New("token is required")
	}

	if tokenType == "activation" {
		admin, err := u.adminRepo.GetByVerifyRegistrationToken(token)
		if err != nil || admin == nil {
			return nil, errors.New("ลิงก์เปิดใช้งานไม่ถูกต้องหรือถูกใช้งานไปแล้ว")
		}
		return admin, nil
	}

	// Default: reset password token
	admin, err := u.adminRepo.GetByVerifyForgotPasswordToken(token)
	if err != nil || admin == nil {
		return nil, errors.New("ลิงก์รีเซ็ตรหัสผ่านไม่ถูกต้องหรือหมดอายุแล้ว")
	}
	return admin, nil
}

func (u *authUseCase) ResetPassword(token, newPassword, tokenType string) error {
	if len(newPassword) < 8 {
		return errors.New("รหัสผ่านต้องมีความยาวอย่างน้อย 8 ตัวอักษร")
	}

	admin, err := u.VerifyToken(token, tokenType)
	if err != nil {
		return err
	}

	hashed, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return err
	}

	updateFields := map[string]interface{}{
		"password_hash":                string(hashed),
		"verify_forgot_password_token": nil,
		"updated_date":                 time.Now(),
	}
	if tokenType == "activation" {
		updateFields["verify_registration_token"] = ""
	}

	if err := u.adminRepo.UpdateFields(admin.ID, updateFields); err != nil {
		return errors.New("เกิดข้อผิดพลาดในการบันทึกรหัสผ่านใหม่ กรุณาลองใหม่อีกครั้ง")
	}

	return nil
}

func (u *authUseCase) UpdateProfile(id, name, lastName string) error {
	trimmedName := strings.TrimSpace(name)
	if trimmedName == "" {
		return errors.New("กรุณาระบุชื่อ")
	}

	// Strictly limit updates to name and last_name (email and phone cannot be changed by user)
	updateFields := map[string]interface{}{
		"name":         trimmedName,
		"last_name":    strings.TrimSpace(lastName),
		"updated_date": time.Now(),
	}

	return u.adminRepo.UpdateFields(id, updateFields)
}
