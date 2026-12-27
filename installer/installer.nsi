Unicode true
!include "MUI2.nsh"
!include "x64.nsh"
!include "nsDialogs.nsh"
!ifndef VERSION
  !define VERSION "1.17.0"
!endif
Name "Blue Village - Controle de Acesso"
OutFile "..\dist\BlueVillage-Setup.exe"
InstallDir "$PROGRAMFILES64\BlueVillage"
RequestExecutionLevel admin
!define MUI_ICON "icon.ico"
!define MUI_UNICON "icon.ico"
!define MUI_WELCOMEPAGE_TEXT "Este assistente instala o sistema de Controle de Acesso do Blue Village Residence.$\r$\n$\r$\nNo computador SERVIDOR, instale antes o PostgreSQL e anote a senha do usuário postgres. O computador da portaria não precisa de banco de dados."
!define MUI_FINISHPAGE_RUN
!define MUI_FINISHPAGE_RUN_TEXT "Abrir o sistema"
!define MUI_FINISHPAGE_RUN_FUNCTION OpenApp
!insertmacro MUI_PAGE_WELCOME
Page custom ModePage ModeLeave
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "PortugueseBR"

!define SVC "BlueVillageAcesso"
!define APP "BlueVillageApp.exe"
!define SHORTCUT "Blue Village - Controle de acesso"
!define WV2 "Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"
!define UNKEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\BlueVillage"

Var Mode    ; "servidor" ou "cliente"
Var RadioServer
Var RadioClient

Function .onInit
  ${IfNot} ${RunningX64}
    MessageBox MB_ICONSTOP "É necessário Windows 64 bits."
    Abort
  ${EndIf}
  SetRegView 64
  ; numa atualização, mantém o tipo já instalado
  ReadRegStr $Mode HKLM "${UNKEY}" "Modo"
  ${If} $Mode != "cliente"
    StrCpy $Mode "servidor"
  ${EndIf}
FunctionEnd

; Instala o componente que desenha a janela do sistema, se o Windows não o tiver.
; Baixa o instalador oficial da Microsoft e só o executa se a assinatura for dela.
Function EnsureWebView2
  ReadRegStr $0 HKLM "SOFTWARE\WOW6432Node\${WV2}" "pv"
  ${If} $0 != ""
  ${AndIf} $0 != "0.0.0.0"
    Return
  ${EndIf}
  DetailPrint "Instalando o Microsoft Edge WebView2 (precisa de internet, pode levar alguns minutos)..."
  InitPluginsDir
  FileOpen $1 "$PLUGINSDIR\webview2.ps1" w
  FileWrite $1 "$$ErrorActionPreference = 'Stop'$\r$\n"
  FileWrite $1 "[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12$\r$\n"
  FileWrite $1 "$$f = Join-Path $$PSScriptRoot 'MicrosoftEdgeWebview2Setup.exe'$\r$\n"
  FileWrite $1 "(New-Object Net.WebClient).DownloadFile('https://go.microsoft.com/fwlink/p/?LinkId=2124703', $$f)$\r$\n"
  FileWrite $1 "$$s = Get-AuthenticodeSignature $$f$\r$\n"
  FileWrite $1 "if ($$s.Status -ne 'Valid' -or $$s.SignerCertificate.Subject -notlike '*O=Microsoft Corporation*') { exit 2 }$\r$\n"
  FileWrite $1 "exit (Start-Process $$f -ArgumentList '/silent','/install' -Wait -PassThru).ExitCode$\r$\n"
  FileClose $1
  nsExec::ExecToLog 'powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "$PLUGINSDIR\webview2.ps1"'
  Pop $0
  ReadRegStr $1 HKLM "SOFTWARE\WOW6432Node\${WV2}" "pv"
  ${If} $1 == ""
  ${OrIf} $1 == "0.0.0.0"
    MessageBox MB_ICONEXCLAMATION "Não foi possível instalar o Microsoft Edge WebView2 (código $0).$\r$\n$\r$\nVerifique a internet e execute este instalador de novo, ou baixe o WebView2 Runtime no site da Microsoft." /SD IDOK
  ${EndIf}
FunctionEnd

Function ModePage
  !insertmacro MUI_HEADER_TEXT "Tipo de computador" "Como este computador será usado?"
  nsDialogs::Create 1018
  Pop $0
  ${NSD_CreateRadioButton} 0 10u 100% 12u "Servidor (guarda o banco de dados e fala com as antenas e faciais)"
  Pop $RadioServer
  ${NSD_CreateLabel} 12u 24u 95% 20u "Também é a opção quando a portaria usa um único computador."
  Pop $0
  ${NSD_CreateRadioButton} 0 54u 100% 12u "Computador da portaria (acessa o servidor pela rede)"
  Pop $RadioClient
  ${NSD_CreateLabel} 12u 68u 95% 20u "Ao abrir o sistema, informe o IP do servidor. Não precisa de PostgreSQL."
  Pop $0
  ${If} $Mode == "cliente"
    ${NSD_Check} $RadioClient
  ${Else}
    ${NSD_Check} $RadioServer
  ${EndIf}
  nsDialogs::Show
FunctionEnd

Function ModeLeave
  ${NSD_GetState} $RadioClient $0
  ${If} $0 == ${BST_CHECKED}
    ${If} $Mode != "cliente"
    ${AndIf} ${FileExists} "$INSTDIR\bluevillage.exe"
      MessageBox MB_YESNO|MB_ICONEXCLAMATION "Este computador é hoje o SERVIDOR. Ao continuar, o serviço será removido e ele passará a acessar outro servidor. O banco de dados não é apagado.$\r$\n$\r$\nVocê já fez o backup e restaurou no novo servidor?" IDYES +2
      Abort
    ${EndIf}
    StrCpy $Mode "cliente"
  ${Else}
    StrCpy $Mode "servidor"
  ${EndIf}
FunctionEnd

Function OpenApp
  ; pelo Explorer, para o aplicativo não herdar o modo administrador do instalador
  Exec '"$WINDIR\explorer.exe" "$INSTDIR\${APP}"'
FunctionEnd

Section
  SetShellVarContext all
  ; para o serviço e o aplicativo em caso de atualização
  nsExec::ExecToLog 'net stop ${SVC}'
  nsExec::ExecToLog 'taskkill /F /IM ${APP}'
  SetOutPath "$INSTDIR"
  SetOverwrite try
  ClearErrors
  File "..\dist\${APP}"
  File "icon.ico"
  nsExec::ExecToLog 'netsh advfirewall firewall delete rule name="BlueVillage"'
  Call EnsureWebView2

  ${If} $Mode == "cliente"
    nsExec::ExecToLog 'sc delete ${SVC}'
    Delete "$INSTDIR\bluevillage.exe"
    FileOpen $0 "$INSTDIR\cliente.txt" w
    FileWrite $0 "computador da portaria"
    FileClose $0
    CreateDirectory "$SMPROGRAMS\Blue Village"
    CreateShortcut "$SMPROGRAMS\Blue Village\Configurar servidor.lnk" "$INSTDIR\${APP}" "-config"
  ${Else}
    Delete "$INSTDIR\cliente.txt"
    Delete "$SMPROGRAMS\Blue Village\Configurar servidor.lnk"
    File "..\dist\bluevillage.exe"
  ${EndIf}
  ${If} ${Errors}
    MessageBox MB_ICONSTOP "Não foi possível substituir o programa. Feche o sistema e tente novamente."
    Abort
  ${EndIf}

  ${If} $Mode == "servidor"
    ; dados (senha do banco e backups): acesso somente para SISTEMA e Administradores
    ReadEnvStr $0 ProgramData
    CreateDirectory "$0\BlueVillage"
    nsExec::ExecToLog 'icacls "$0\BlueVillage" /inheritance:r /grant:r *S-1-5-18:(OI)(CI)F *S-1-5-32-544:(OI)(CI)F'

    nsExec::ExecToLog 'sc create ${SVC} binPath= "\"$INSTDIR\bluevillage.exe\"" start= delayed-auto DisplayName= "Blue Village - Controle de Acesso"'
    nsExec::ExecToLog 'sc config ${SVC} binPath= "\"$INSTDIR\bluevillage.exe\"" start= delayed-auto'
    nsExec::ExecToLog 'sc failure ${SVC} reset= 86400 actions= restart/5000/restart/10000/restart/60000'
    nsExec::ExecToLog 'sc failureflag ${SVC} 1'
    nsExec::ExecToLog 'netsh advfirewall firewall add rule name="BlueVillage" dir=in action=allow protocol=TCP localport=8080,8443 profile=private,domain program="$INSTDIR\bluevillage.exe"'
    nsExec::ExecToLog 'net start ${SVC}'
  ${EndIf}

  ; remove os atalhos antigos, que abriam o navegador
  Delete "$INSTDIR\Blue Village.url"
  Delete "$DESKTOP\Blue Village.url"
  Delete "$SMPROGRAMS\Blue Village\Blue Village.url"
  Delete "$INSTDIR\${SHORTCUT}.url"
  Delete "$DESKTOP\${SHORTCUT}.url"
  Delete "$SMPROGRAMS\Blue Village\${SHORTCUT}.url"

  CreateShortcut "$DESKTOP\${SHORTCUT}.lnk" "$INSTDIR\${APP}"
  CreateDirectory "$SMPROGRAMS\Blue Village"
  CreateShortcut "$SMPROGRAMS\Blue Village\${SHORTCUT}.lnk" "$INSTDIR\${APP}"

  WriteUninstaller "$INSTDIR\desinstalar.exe"
  WriteRegStr HKLM "${UNKEY}" "Modo" "$Mode"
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
  nsExec::ExecToLog 'taskkill /F /IM ${APP}'
  nsExec::ExecToLog 'sc delete ${SVC}'
  nsExec::ExecToLog 'netsh advfirewall firewall delete rule name="BlueVillage"'
  Delete "$INSTDIR\bluevillage.exe"
  Delete "$INSTDIR\icon.ico"
  Delete "$INSTDIR\${APP}"
  Delete "$INSTDIR\cliente.txt"
  Delete "$SMPROGRAMS\Blue Village\Configurar servidor.lnk"
  Delete "$INSTDIR\desinstalar.exe"
  RMDir "$INSTDIR"
  Delete "$DESKTOP\${SHORTCUT}.lnk"
  Delete "$SMPROGRAMS\Blue Village\${SHORTCUT}.lnk"
  RMDir "$SMPROGRAMS\Blue Village"
  DeleteRegKey HKLM "${UNKEY}"
  ; o banco de dados e os backups são preservados
SectionEnd
