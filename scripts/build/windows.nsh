!include "LogicLib.nsh"
!include "Win\COM.nsh"
!include "Win\Propkey.nsh"
!define PLUME_ID "ai.plume.app"

; 开始菜单与桌面快捷方式必须使用与进程一致的 AppUserModelID，确保通知与任务栏分组统一。
Function PlumeShortcutIdentity
  Exch $0
  Push $1
  Push $2
  Push $3
  Push $4
  Push $5
  Push $6
  StrCpy $6 20
  retry_store:
    System::Call 'shell32::SHGetPropertyStoreFromParsingName(w r0, p 0, i 2, g "${IID_IPropertyStore}", *p.r1)i.r5'
    ${If} $5 = 0
      Goto store_ready
    ${EndIf}
    IntOp $6 $6 - 1
    ${If} $6 > 0
      Sleep 100
      Goto retry_store
    ${EndIf}
  store_ready:
  ${If} $5 = 0
    System::Call '*${SYSSTRUCT_PROPERTYKEY}(${PKEY_AppUserModel_ID})p.r2'
    System::Call '*(&w128 "${PLUME_ID}")p.r3'
    System::Call '*${SYSSTRUCT_PROPVARIANT}(${VT_LPWSTR})p.r4'
    ${V_SetPointer} $4 ${VT_LPWSTR} r3
    ${IPropertyStore::SetValue} $1 '($2,$4).r5'
    ${If} $5 = 0
      ${IPropertyStore::Commit} $1 '().r5'
    ${EndIf}
    ${IUnknown::Release} $1 ""
    System::Free $4
    System::Free $3
    System::Free $2
  ${EndIf}
  ${If} $5 != 0
    SetErrorLevel 3
    Abort "AppUserModelID ($5) $0"
  ${EndIf}
  Pop $6
  Pop $5
  Pop $4
  Pop $3
  Pop $2
  Pop $1
  Pop $0
FunctionEnd

!macro customInstall
  WriteRegStr HKCU "Software\Classes\AppUserModelId\${PLUME_ID}" "DisplayName" "Plume"
  WriteRegStr HKCU "Software\Classes\AppUserModelId\${PLUME_ID}" "IconUri" "$INSTDIR\icon.png"
  WriteRegStr HKCU "Software\Classes\plume" "AppUserModelID" "${PLUME_ID}"
  Push "$SMPROGRAMS\Plume.lnk"
  Call PlumeShortcutIdentity
  IfFileExists "$DESKTOP\Plume.lnk" 0 +3
    Push "$DESKTOP\Plume.lnk"
    Call PlumeShortcutIdentity
!macroend

!macro customDesktopShortcut
  Push "$DESKTOP\Plume.lnk"
  Call PlumeShortcutIdentity
!macroend

!macro customUnInstall
  DeleteRegKey HKCU "Software\Classes\AppUserModelId\${PLUME_ID}"
!macroend
