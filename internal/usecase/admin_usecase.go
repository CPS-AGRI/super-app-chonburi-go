package usecase

import (
	"errors"
	"fmt"
	"log"
	"super-app-chonburi-go/internal/domain"
	"super-app-chonburi-go/pkg/mail"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type adminUseCase struct {
	adminRepo   domain.AdminRepository
	mailSender  mail.EmailSender
	frontendURL string
}

func NewAdminUseCase(adminRepo domain.AdminRepository, mailSender mail.EmailSender, frontendURL string) domain.AdminUseCase {
	return &adminUseCase{
		adminRepo:   adminRepo,
		mailSender:  mailSender,
		frontendURL: frontendURL,
	}
}

func (u *adminUseCase) GetAdmins(query domain.AdminQuery) (*domain.PaginatedAdminResponse, error) {
	if query.PageNumber < 1 {
		query.PageNumber = 1
	}
	if query.PageSize < 1 {
		query.PageSize = 20
	}
	return u.adminRepo.GetPaginated(query)
}

func (u *adminUseCase) GetAdminByID(id string) (*domain.Admin, error) {
	admin, err := u.adminRepo.GetByID(id)
	if err != nil {
		return nil, err
	}
	if admin == nil {
		return nil, errors.New("admin not found")
	}
	return admin, nil
}

func (u *adminUseCase) CreateAdmin(admin *domain.Admin) error {
	if admin.Email == "" {
		return errors.New("email is required")
	}

	// 1. Validate Email Uniqueness (Must not exist in system)
	existingAdmin, _ := u.adminRepo.GetByEmail(admin.Email)
	if existingAdmin != nil {
		return errors.New("email already exists")
	}

	// 2. Generate One-Time Activation Token
	activationToken := domain.NewUUID()
	admin.VerifyRegistrationToken = activationToken

	// 3. Set Initial Password Hash (if provided hash it, otherwise hash random UUID)
	if admin.Password != "" {
		hashed, err := bcrypt.GenerateFromPassword([]byte(admin.Password), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		admin.PasswordHash = string(hashed)
	} else {
		// Temporary placeholder hash until user sets password via activation link
		randomTempPass := domain.NewUUID()
		hashed, err := bcrypt.GenerateFromPassword([]byte(randomTempPass), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		admin.PasswordHash = string(hashed)
	}

	admin.ID = domain.NewUUID()
	admin.CreatedBy = "system"
	admin.UpdatedBy = "system"
	admin.CreatedDate = time.Now()
	admin.UpdatedDate = time.Now()

	admin.Departments = []domain.Department{}
	for _, deptID := range admin.DepartmentIds {
		admin.Departments = append(admin.Departments, domain.Department{ID: deptID})
	}

	if err := u.adminRepo.Create(admin); err != nil {
		return err
	}

	// 4. Send Activation Email to Staff
	if u.mailSender != nil {
		go func(targetEmail, name, lastName, token string) {
			activationLink := fmt.Sprintf("%s/reset-password?token=%s&type=activation", u.frontendURL, token)
			subject := "คำเชิญเข้าใช้งานระบบ อบจ. ชลบุรี (Chonburi PAO Connext)"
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
							ผู้ดูแลระบบได้สร้างบัญชีผู้ใช้งานสำหรับคุณในระบบจัดการ <strong>Chonburi PAO Connext</strong> เรียบร้อยแล้ว กรุณากดปุ่มด้านล่างเพื่อเปิดใช้งานบัญชีและตั้งรหัสผ่านของคุณ
						</p>
						<table role="presentation" border="0" cellpadding="0" cellspacing="0" style="margin: 32px auto;">
							<tr>
								<td align="center" style="border-radius: 30px; background: linear-gradient(135deg, #00A5D6 0%%, #0284c7 100%%); box-shadow: 0 4px 14px rgba(0,165,214,0.4);">
									<a href="%s" target="_blank" rel="noopener noreferrer" style="display: inline-block; padding: 15px 36px; font-family: 'Prompt', 'Segoe UI', Arial, sans-serif; font-size: 15px; font-weight: 700; color: #ffffff; text-decoration: none; border-radius: 30px; letter-spacing: 0.3px;">
										เปิดใช้งานบัญชีและตั้งรหัสผ่าน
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
								* ลิงก์นี้มีอายุการใช้งาน 48 ชั่วโมง เพื่อความปลอดภัยของข้อมูล
							</p>
						</div>
					</div>
				</div>
			</div>
			`, name, lastName, activationLink, activationLink, activationLink)

			if err := u.mailSender.SendHTML([]string{targetEmail}, subject, body); err != nil {
				log.Printf("⚠️ [Mail Error] Failed to send activation email to %s: %v", targetEmail, err)
			} else {
				log.Printf("📧 [Mail Success] Activation email sent to %s", targetEmail)
			}
		}(admin.Email, admin.Name, admin.LastName, activationToken)
	}

	return nil
}

func (u *adminUseCase) UpdateAdmin(admin *domain.Admin) error {
	existingAdmin, err := u.adminRepo.GetByID(admin.ID)
	if err != nil || existingAdmin == nil {
		return errors.New("admin not found")
	}

	existingAdmin.Email = admin.Email
	existingAdmin.Name = admin.Name
	existingAdmin.LastName = admin.LastName
	existingAdmin.Phone = admin.Phone
	existingAdmin.Position = admin.Position
	existingAdmin.RoleId = admin.RoleId
	existingAdmin.UpdatedBy = "system"
	existingAdmin.UpdatedDate = time.Now()

	if admin.Password != "" {
		hashed, err := bcrypt.GenerateFromPassword([]byte(admin.Password), bcrypt.DefaultCost)
		if err != nil {
			return err
		}
		existingAdmin.PasswordHash = string(hashed)
	}

	existingAdmin.Departments = []domain.Department{}
	for _, deptID := range admin.DepartmentIds {
		existingAdmin.Departments = append(existingAdmin.Departments, domain.Department{ID: deptID})
	}

	return u.adminRepo.Update(existingAdmin)
}

func (u *adminUseCase) DeleteAdmin(id string) error {
	return u.adminRepo.Delete(id)
}

func (u *adminUseCase) ResendActivation(id string) (string, error) {
	admin, err := u.adminRepo.GetByID(id)
	if err != nil || admin == nil {
		return "", errors.New("ไม่พบบัญชีผู้ใช้งานในระบบ")
	}

	token := admin.VerifyRegistrationToken
	if token == "" {
		token = domain.NewUUID()
		if err := u.adminRepo.UpdateFields(admin.ID, map[string]interface{}{
			"verify_registration_token": token,
			"updated_date":              time.Now(),
		}); err != nil {
			return "", err
		}
	}

	activationLink := fmt.Sprintf("%s/reset-password?token=%s&type=activation", u.frontendURL, token)

	// Send Activation Email to Staff
	if u.mailSender != nil {
		go func(targetEmail, name, lastName, link string) {
			subject := "คำเชิญเข้าใช้งานระบบ อบจ. ชลบุรี (Chonburi PAO Connext)"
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
							ผู้ดูแลระบบได้ส่งคำเชิญสำหรับเปิดใช้งานบัญชีและตั้งรหัสผ่านของคุณในระบบ <strong>Chonburi PAO Connext</strong> อีกครั้ง กรุณากดปุ่มด้านล่างเพื่อเปิดใช้งานบัญชีและตั้งรหัสผ่านของคุณ
						</p>
						<table role="presentation" border="0" cellpadding="0" cellspacing="0" style="margin: 32px auto;">
							<tr>
								<td align="center" style="border-radius: 30px; background: linear-gradient(135deg, #00A5D6 0%%, #0284c7 100%%); box-shadow: 0 4px 14px rgba(0,165,214,0.4);">
									<a href="%s" target="_blank" rel="noopener noreferrer" style="display: inline-block; padding: 15px 36px; font-family: 'Prompt', 'Segoe UI', Arial, sans-serif; font-size: 15px; font-weight: 700; color: #ffffff; text-decoration: none; border-radius: 30px; letter-spacing: 0.3px;">
										เปิดใช้งานบัญชีและตั้งรหัสผ่าน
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
								* ลิงก์นี้มีอายุการใช้งาน 48 ชั่วโมง เพื่อความปลอดภัยของข้อมูล
							</p>
						</div>
					</div>
				</div>
			</div>
			`, name, lastName, link, link, link)

			if err := u.mailSender.SendHTML([]string{targetEmail}, subject, body); err != nil {
				log.Printf("⚠️ [Mail Error] Failed to resend activation email to %s: %v", targetEmail, err)
			} else {
				log.Printf("📧 [Mail Success] Activation email resent to %s", targetEmail)
			}
		}(admin.Email, admin.Name, admin.LastName, activationLink)
	}

	return activationLink, nil
}
