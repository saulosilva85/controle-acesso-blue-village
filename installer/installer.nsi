Unicode true
!include "MUI2.nsh"
!include "x64.nsh"
!ifndef VERSION
  !define VERSION "1.13.0"
!endif
Name "Blue Village - Controle de Acesso"
OutFile "..\dist\BlueVillage-Setup.exe"
InstallDir "$PROGRAMFILES64\BlueVillage"
RequestExecutionLevel admin
!define MUI_ICON "icon.ico"
!define MUI_UNICON "icon.ico"
!define MUI_WELCOMEPAGE_TEXT "Este assistente instala o sistema de Controle de Acesso do Blue Village Residence.$\r$\n$\r$\nAntes de continuar, instale o PostgreSQL neste servidor e anote a senha do usuário postgres."
!define MUI_FINISHPAGE_RUN
!define MUI_FINISHPAGE_RUN_TEXT "Abrir o sistema no navegador"
!define MUI_FINISHPAGE_RUN_FUNCTION OpenApp
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "PortugueseBR"

!define SVC "BlueVillageAcesso"
!define SHORTCUT "Blue Village - Controle de acesso"
!define UNKEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\BlueVillage"

Function .onInit
  ${IfNot} ${RunningX64}
    MessageBox MB_ICONSTOP "É necessário Windows 64 bits."
    Abort
  ${EndIf}
  SetRegView 64
FunctionEnd

Function OpenApp
  ExecShell "open" "http://localhost:8080"
FunctionEnd

Section
  SetShellVarContext all
  ; para o serviço em caso de atualização
  nsExec::ExecToLog 'net stop ${SVC}'
  SetOutPath "$INSTDIR"
  SetOverwrite try
  ClearErrors
  File "..\dist\bluevillage.exe"
  ${If} ${Errors}
    MessageBox MB_ICONSTOP "Não foi possível substituir o programa. Pare o serviço ${SVC} e tente novamente."
    Abort
  ${EndIf}
  File "icon.ico"

  ; dados (senha do banco e backups): acesso somente para SISTEMA e Administradores
  ReadEnvStr $0 ProgramData
  CreateDirectory "$0\BlueVillage"
  nsExec::ExecToLog 'icacls "$0\BlueVillage" /inheritance:r /grant:r *S-1-5-18:(OI)(CI)F *S-1-5-32-544:(OI)(CI)F'

  nsExec::ExecToLog 'sc create ${SVC} binPath= "\"$INSTDIR\bluevillage.exe\"" start= delayed-auto DisplayName= "Blue Village - Controle de Acesso"'
  nsExec::ExecToLog 'sc config ${SVC} binPath= "\"$INSTDIR\bluevillage.exe\"" start= delayed-auto'
  nsExec::ExecToLog 'sc failure ${SVC} reset= 86400 actions= restart/5000/restart/10000/restart/60000'
  nsExec::ExecToLog 'sc failureflag ${SVC} 1'
  nsExec::ExecToLog 'netsh advfirewall firewall delete rule name="BlueVillage"'
  nsExec::ExecToLog 'netsh advfirewall firewall add rule name="BlueVillage" dir=in action=allow protocol=TCP localport=8080,8443 profile=private,domain program="$INSTDIR\bluevillage.exe"'
  nsExec::ExecToLog 'net start ${SVC}'

  ; remove o atalho com o nome antigo
  Delete "$INSTDIR\Blue Village.url"
  Delete "$DESKTOP\Blue Village.url"
  Delete "$SMPROGRAMS\Blue Village\Blue Village.url"

  WriteINIStr "$INSTDIR\${SHORTCUT}.url" "InternetShortcut" "URL" "http://localhost:8080"
  WriteINIStr "$INSTDIR\${SHORTCUT}.url" "InternetShortcut" "IconFile" "$INSTDIR\icon.ico"
  WriteINIStr "$INSTDIR\${SHORTCUT}.url" "InternetShortcut" "IconIndex" "0"
  CopyFiles /SILENT "$INSTDIR\${SHORTCUT}.url" "$DESKTOP"
  CreateDirectory "$SMPROGRAMS\Blue Village"
  CopyFiles /SILENT "$INSTDIR\${SHORTCUT}.url" "$SMPROGRAMS\Blue Village"

  WriteUninstaller "$INSTDIR\desinstalar.exe"
  WriteRegStr HKLM "${UNKEY}" "DisplayName" "Blue Village - Controle de Acesso"
  WriteRegStr HKLM "${UNKEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKLM "${UNKEY}" "DisplayIcon" "$INSTDIR\icon.ico"
  WriteRegStr HKLM "${UNKEY}" "UninstallString" '"$INSTDIR\desinstalar.exe"'
SectionEnd

Function un.onInit
  SetRegView 64
FunctionEnd

Section "Uninstall"
  SetShellVarContext all
  nsExec::ExecToLog 'net stop ${SVC}'
  nsExec::ExecToLog 'sc delete ${SVC}'
  nsExec::ExecToLog 'netsh advfirewall firewall delete rule name="BlueVillage"'
  Delete "$INSTDIR\bluevillage.exe"
  Delete "$INSTDIR\icon.ico"
  Delete "$INSTDIR\${SHORTCUT}.url"
  Delete "$INSTDIR\desinstalar.exe"
  RMDir "$INSTDIR"
  Delete "$DESKTOP\${SHORTCUT}.url"
  Delete "$SMPROGRAMS\Blue Village\${SHORTCUT}.url"
  RMDir "$SMPROGRAMS\Blue Village"
  DeleteRegKey HKLM "${UNKEY}"
  ; o banco de dados e os backups são preservados
SectionEnd
