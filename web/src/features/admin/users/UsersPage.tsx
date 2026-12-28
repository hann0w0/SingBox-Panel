import { useState } from 'react'
import { Navigate, useNavigate, useSearchParams } from 'react-router-dom'
import { Plus } from 'lucide-react'
import { Button } from '../../../components/ui/button'
import { useAuth } from '../../../lib/store'
import { PageHeader } from '../../../components/PageShell'
import Users from './Users'
import { UserAccountDialog } from './UserDialogs'
import '../../../styles/users.css'

export default function UsersPage() {
  const [params] = useSearchParams()
  const user = useAuth((state) => state.user)
  const navigate = useNavigate()
  const [creating, setCreating] = useState(false)
  // Bookmarks to the former subscription tab now open the administrator's row.
  if (params.get('tab') === 'subscription' && user) return <Navigate to={`/admin/users/${user.id}`} replace />
  return <div className="um-page">
    <PageHeader
      title="用户"
      actions={
        <Button className="h-[34px] gap-1.5 px-3 text-[13px]" onClick={() => setCreating(true)}>
          <Plus className="size-3.5" />
          新增用户
        </Button>
      }
    />
    <Users />
    {creating && <UserAccountDialog onClose={() => setCreating(false)} onSaved={(created) => navigate(`/admin/users/${created.id}`)} />}
  </div>
}
